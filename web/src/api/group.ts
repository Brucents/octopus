import { useMutation, useQuery } from '@tanstack/react-query';
import { useDebounce } from '@uidotdev/usehooks';
import { useEffect } from 'react';
import { applyKeyHealthUpdate, channelGrantListQueryOptions, channelHealthQueryKey, type ChannelKeyRuntime, type KeyHealthState } from './channel';
import { apiRequest, queryClient } from './client';
import { groupListQueryOptions } from './queries';

// GroupMode 表示分组的手动或故障转移路由模式。
export type GroupMode = 'manual' | 'failover';
export type GroupKeyStrategy = 'priority' | 'round_robin';

// GroupRelayConfig 保存分组 Relay 配置。
export interface GroupRelayConfig {
    member_max_attempts: number;
    member_retry_interval_seconds: number;
    member_non_stream_response_timeout_seconds: number;
    member_stream_first_event_timeout_seconds: number;
    member_cooldown_seconds: number;
    member_affinity_seconds: number;
    key_cooldown_seconds: number;
}

// GroupItem 是分组内一条可路由的成员，对应一条渠道授权。
// 名称、所属渠道与可用性由后端补齐：授权是 (模型, 凭据) 的组合，界面只需展示与排序，无需再按主键回查。
export interface GroupItem {
    id: number;
    group_id: number;
    channel_grant_id: number;
    channel_model_id: number;
    channel_key_id: number;
    automatic: boolean;
    priority: number;
    channel_id: number;
    channel_name: string;
    model_name: string;
    key_name: string;
    protocols: number; // 该授权支持的 Protocol 位掩码。
    available: boolean; // 为假表示该成员当前无法转发，但仍会列出以便移除。
}

// 勾选整个渠道也覆盖后续新增的 Key，单独勾选的 Key 始终按 ID 生效。
export interface GroupMatchRule {
    match_regex: string;
    scope: 'all' | 'include' | 'exclude';
    channel_ids: number[];
    key_ids: number[];
}

export interface GroupSource {
    id: number;
    name: string;
    keys: { id: number; name: string }[];
}

interface GroupGrantMatches {
    grant_ids: number[];
    counts: number[];
}

// CooldownDetail 描述节点熔断或授权冷却的触发原因与关联请求。
export interface CooldownDetail {
    until: number;
    event_id?: string;
    decision_reason?: string;
    failure_class?: string;
    http_status?: number;
    error_summary?: string;
    trigger_request_id?: string;
    trigger_attempt_no?: number;
    updated_at?: number;
}

// GroupRuntime 是分组的实时路由状态。
// current_model_id 表示当前选中的渠道模型节点（手动模式下即人工锁定节点）；
// current_item_id 表示最近一次实际调度的成员，尚未发生调度时为 0。
export interface GroupRuntime {
    group_id: number;
    revision?: number;
    current_item_id: number;
    probe_item_id: number;
    current_model_id: number;
    probe_model_id: number;
    affinity_until: number;
    cooldowns: Record<number, number>;
    node_cooldowns: Record<number, number>;
    cooldown_details?: Record<number, CooldownDetail>;
    node_cooldown_details?: Record<number, CooldownDetail>;
    key_health: Record<number, KeyHealthState>;
    rr_cursor: Record<number, number>; // 各渠道模型节点下一次轮询的起始下标。
}

// Group 是客户端模型名称对应的渠道分组。
export interface Group {
    id: number;
    name: string;
    match_rules: GroupMatchRule[];
    excluded_grant_ids: number[];
    mode: GroupMode;
    key_strategy: GroupKeyStrategy;
    relay_config: GroupRelayConfig;
    items: GroupItem[]; // 恒为数组，后端读取侧承诺不为 null。
    runtime: GroupRuntime; // 随分组一并返回；当前选中节点读 runtime.current_model_id，最近实际调度成员读 runtime.current_item_id。
}

// GroupItemInput 是提交的成员，按渠道授权主键引用；提交顺序即优先级顺序。
export interface GroupItemInput {
    channel_grant_id: number;
    automatic: boolean;
}

// GroupCreateRequest 是创建分组的请求。
export interface GroupCreateRequest {
    name: string;
    match_rules: GroupMatchRule[];
    excluded_grant_ids: number[];
    mode: GroupMode;
    key_strategy: GroupKeyStrategy;
    relay_config: GroupRelayConfig;
    items: GroupItemInput[];
}

// GroupUpdateRequest 是分组配置、成员与当前成员的变更；items 为整体替换，按授权主键匹配保留已有成员。
// 只提交发生变化的字段；当前成员是分组的普通字段，与其余变更共用本请求。
export interface GroupUpdateRequest extends Partial<GroupCreateRequest> {
    remove_item_id?: number; // 移除单项时仅提交成员 ID。
    remove_item_ids?: number[];
    active_item_id?: number; // 手动模式指定的当前成员，0 表示取消选择。
}

// keyHealthVersionTracker 跨分组记录每把凭据已观察到的最新状态（含已恢复删除的条目），
// 避免较旧的 runtime 快照覆盖刚刚到达的 key_health 恢复或异常事件。
const keyHealthVersionTracker = new Map<number, { revision: number; updatedAt: number; status: KeyHealthState['status'] }>();

function recordKeyHealthVersion(state: KeyHealthState): boolean {
    const prev = keyHealthVersionTracker.get(state.channel_key_id);
    const rev = state.revision ?? 0;
    if (prev) {
        if (rev > 0 && prev.revision > 0 && rev < prev.revision) return false;
        if ((rev === 0 || prev.revision === 0) && state.updated_at < prev.updatedAt) return false;
    }
    keyHealthVersionTracker.set(state.channel_key_id, {
        revision: Math.max(rev, prev?.revision ?? 0),
        updatedAt: Math.max(state.updated_at, prev?.updatedAt ?? 0),
        status: state.status,
    });
    return true;
}

function mergeGroupRuntime(current: Group | undefined, update: GroupRuntime): Group | undefined {
    if (!current || current.id !== update.group_id) return current;
    const currentRev = current.runtime.revision ?? 0;
    const incomingRev = update.revision ?? 0;
    if (incomingRev > 0 && currentRev > 0 && incomingRev < currentRev) {
        return current;
    }
    const mergedKeyHealth: Record<number, KeyHealthState> = { ...(update.key_health ?? {}) };
    // 对齐已观察到的最新 key_health 版本：如果某把凭据已在更高版本恢复 OK，不得被旧快照复活。
    for (const keyIdText of Object.keys(mergedKeyHealth)) {
        const keyId = Number(keyIdText);
        const snapState = mergedKeyHealth[keyId];
        const tracked = keyHealthVersionTracker.get(keyId);
        if (!tracked) continue;
        const snapRev = snapState.revision ?? 0;
        const isStale = snapRev > 0 && tracked.revision > 0
            ? snapRev < tracked.revision
            : snapState.updated_at < tracked.updatedAt;
        if (isStale) {
            if (tracked.status === 'ok') {
                delete mergedKeyHealth[keyId];
            } else if (current.runtime.key_health?.[keyId]) {
                mergedKeyHealth[keyId] = current.runtime.key_health[keyId];
            }
        }
    }
    // 如果当前缓存里有比快照更新的非 OK 凭据状态，同样保留。
    for (const keyIdText of Object.keys(current.runtime.key_health ?? {})) {
        const keyId = Number(keyIdText);
        if (mergedKeyHealth[keyId]) continue;
        const curState = current.runtime.key_health[keyId];
        const tracked = keyHealthVersionTracker.get(keyId);
        if (tracked && tracked.status !== 'ok') {
            mergedKeyHealth[keyId] = curState;
        }
    }
    return {
        ...current,
        runtime: {
            ...update,
            key_health: mergedKeyHealth,
        },
    };
}

// 凭据健康跨分组共享；只更新引用该凭据的缓存，并忽略旧事件。
export function applyGroupKeyHealthUpdate(group: Group | undefined, update: KeyHealthState) {
    if (!group?.items.some((item) => item.channel_key_id === update.channel_key_id)) return group;
    const existing = group.runtime.key_health?.[update.channel_key_id];
    const incomingRev = update.revision ?? 0;
    const existingRev = existing?.revision ?? 0;
    if (existing) {
        if (incomingRev > 0 && existingRev > 0 && incomingRev < existingRev) return group;
        if ((incomingRev === 0 || existingRev === 0) && existing.updated_at > update.updated_at) return group;
    }
    const keyHealth = { ...group.runtime.key_health };
    if (update.status === 'ok') delete keyHealth[update.channel_key_id];
    else keyHealth[update.channel_key_id] = update;
    return { ...group, runtime: { ...group.runtime, key_health: keyHealth } };
}

// writeGroupCache 把一份分组写回列表与详情两处缓存，已存在则替换，不存在则插入。
// 写操作的响应与事件流都经由此处收敛，两处读的是同一份数据，无需再重新拉取列表。
function writeGroupCache(group: Group) {
    queryClient.setQueryData(groupListQueryOptions.queryKey, (current: Group[] | undefined) => {
        if (!current) return current;
        const next = current.filter((item) => item.id !== group.id);
        next.push(group);
        // 与后端 op.GroupList 的定序保持一致：API Key 表单的模型选择器没有排序开关，依赖列表自带的名称顺序。
        next.sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
        return next;
    });
    queryClient.setQueryData(['groups', 'detail', group.id], group);
}

// removeGroupCache 从列表与详情两处缓存移除一个分组。
function removeGroupCache(id: number) {
    queryClient.setQueryData(groupListQueryOptions.queryKey, (current: Group[] | undefined) =>
        current?.filter((item) => item.id !== id)
    );
    queryClient.removeQueries({ queryKey: ['groups', 'detail', id] });
}

// useGroupList 获取全部分组，并由明确需要实时状态的页面控制是否订阅事件流。
export function useGroupList(enabled = true, eventsEnabled = false) {
    const query = useQuery({ ...groupListQueryOptions, enabled });

    useGroupEventStream(enabled && eventsEnabled);

    return query;
}

// 范围选择还要列出尚无模型授权的渠道和 Key，仅使用名称和 ID。
export function useGroupSources(enabled: boolean) {
    return useQuery({
        queryKey: [...channelGrantListQueryOptions.queryKey, 'sources'],
        queryFn: ({ signal }) => apiRequest<GroupSource[]>('/api/v1/group/sources', { signal }),
        enabled,
    });
}

// 输入停顿后再请求，以整组规则为查询键，避免较早的结果覆盖当前预览。
export function useGroupGrantMatches(rules: GroupMatchRule[], enabled: boolean) {
    const debouncedRules = useDebounce(rules, 250);
    return useQuery({
        queryKey: [...channelGrantListQueryOptions.queryKey, 'match', rules],
        queryFn: ({ signal }) => apiRequest<GroupGrantMatches>('/api/v1/group/match', {
            method: 'POST', body: { match_rules: rules }, signal,
        }),
        enabled: enabled && rules.length > 0 && rules === debouncedRules,
        retry: false,
        gcTime: 0,
    });
}

// useGroup 获取单个分组，供只关心一个分组的页面使用；实时状态按需订阅。
export function useGroup(id: number | undefined, enabled = true, eventsEnabled = false) {
    const query = useQuery({
        queryKey: ['groups', 'detail', id],
        queryFn: () => apiRequest<Group>(`/api/v1/group/get/${id}`),
        enabled: enabled && id !== undefined,
    });

    useGroupEventStream(enabled && eventsEnabled);

    return query;
}

// groupEventSource 是全应用共享的一条分组事件连接，由订阅方引用计数维持。
// 列表页与日志详情可能同时订阅，各自建连会白占浏览器对同域的连接数。
let groupEventSource: EventSource | null = null;
let groupEventRefCount = 0; // 当前订阅该连接的组件数量，归零时关闭连接。

// useGroupEventStream 订阅分组的变更事件与运行状态增量，并写回列表与详情两处缓存。
export function useGroupEventStream(enabled: boolean) {
    useEffect(() => {
        if (!enabled) return;

        groupEventRefCount++;
        if (!groupEventSource) {
            const source = new EventSource('./api/v1/group/events', { withCredentials: true });
            groupEventSource = source;
            source.addEventListener('changed', (event) => {
                writeGroupCache(JSON.parse((event as MessageEvent<string>).data) as Group);
            });
            source.addEventListener('deleted', (event) => {
                removeGroupCache(Number((event as MessageEvent<string>).data));
            });
            source.addEventListener('runtime', (event) => {
                const update = JSON.parse((event as MessageEvent<string>).data) as GroupRuntime;
                queryClient.setQueryData(groupListQueryOptions.queryKey, (current: Group[] | undefined) =>
                    current?.map((group) => mergeGroupRuntime(group, update) as Group)
                );
                queryClient.setQueryData(['groups', 'detail', update.group_id], (current: Group | undefined) =>
                    mergeGroupRuntime(current, update)
                );
            });
            source.addEventListener('key_health', (event) => {
                const update = JSON.parse((event as MessageEvent<string>).data) as KeyHealthState;
                if (!recordKeyHealthVersion(update)) return;
                queryClient.setQueryData<ChannelKeyRuntime[]>(channelHealthQueryKey(update.channel_id),
                    (current) => applyKeyHealthUpdate(current, update));
                queryClient.invalidateQueries({ queryKey: ['channels', 'stats'] });
                queryClient.setQueryData(groupListQueryOptions.queryKey, (current: Group[] | undefined) =>
                    current?.map((group) => applyGroupKeyHealthUpdate(group, update) as Group)
                );
                queryClient.setQueriesData<Group>({ queryKey: ['groups', 'detail'] },
                    (current) => applyGroupKeyHealthUpdate(current, update));
            });
            // 渠道变动和导入会同时影响候选授权、规则范围、预览及多个分组。
            const refreshSources = async () => {
                // 首次加载尚无缓存时，直接失效会复用变更前的请求，导致选择器与预览不一致。
                const groups = { queryKey: ['groups'] };
                const channels = { queryKey: ['channels'] };
                await Promise.all([queryClient.cancelQueries(channels), queryClient.cancelQueries(groups)]);
                await Promise.all([queryClient.invalidateQueries(groups), queryClient.invalidateQueries(channels)]);
            };
            source.addEventListener('sources', refreshSources);
            // 后端不保留事件历史，重连时补齐断线期间的变更。
            source.onopen = refreshSources;
        }

        return () => {
            groupEventRefCount--;
            if (groupEventRefCount > 0) return;
            groupEventSource?.close();
            groupEventSource = null;
        };
    }, [enabled]);
}

// useCreateGroup 创建分组。
export function useCreateGroup() {
    return useMutation({
        mutationFn: (data: GroupCreateRequest) =>
            apiRequest<Group>('/api/v1/group/create', { method: 'POST', body: data }),
        onSuccess: writeGroupCache,
    });
}

// useUpdateGroup 更新分组配置、成员或当前成员，响应即变更后的完整分组。
export function useUpdateGroup() {
    return useMutation({
        mutationFn: ({ id, ...data }: GroupUpdateRequest & { id: number }) =>
            apiRequest<Group>(`/api/v1/group/update/${id}`, { method: 'POST', body: data }),
        onSuccess: writeGroupCache,
    });
}

// useDeleteGroup 删除分组。
export function useDeleteGroup() {
    return useMutation({
        mutationFn: (id: number) =>
            apiRequest<null>(`/api/v1/group/delete/${id}`, { method: 'DELETE' }),
        onSuccess: (_, id) => removeGroupCache(id),
    });
}
