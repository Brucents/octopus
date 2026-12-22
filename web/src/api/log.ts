import { useMutation, useQuery } from '@tanstack/react-query';
import { useEffect, useRef, useState } from 'react';
import { apiRequest, queryClient } from './client';

// RequestState 表示 Relay 请求的实时状态。
export type RequestState = 'running' | 'committed' | 'success' | 'failed' | 'canceled';

// GroupRouteMode 表示分组处理请求的路由模式。
export type GroupRouteMode = 'manual' | 'failover';

// RouteSource 表示单次选路命中当前目标节点的实际来源。
export type RouteSource = 'manual' | 'primary' | 'failover' | 'affinity' | 'probe';

// RelayUsage 保存请求结束后确认的统一 Token 用量。
export interface RelayUsage {
    prompt_tokens: number;
    completion_tokens: number;
    total_tokens: number;
    prompt_tokens_details: {
        cached_tokens: number;
        write_cached_tokens?: number;
    } | null;
}

// RelayLogOverview 是请求状态流发送的轻量进程内请求摘要。
export interface RelayLogOverview {
    id: number;
    request_id: string;
    status: RequestState;
    started_at: string;
    finished_at?: string;
    duration: number;
    first_token_duration: number;
    stream_duration: number;
    response_duration: number;
    model: string;
    reasoning_effort: string;
    protocol: number;
    group_id: number;
    group_name: string;
    group_mode?: GroupRouteMode;
    route_source?: RouteSource;
    api_key_name: string;
    streaming: boolean;
    usage: RelayUsage;
    usage_status?: string;
    cost: number;
    output_events: number;
    output_chars: number;
    round: number;
    attempt_count: number;
    failed_attempt_count: number;
    round_started_at: string;
    target_channel_id: number;
    target_channel_name: string;
    target_channel_key_id: number;
    target_key_name: string;
    target_channel_model_id: number;
    target_channel_key: string;
    target_model: string;
    target_protocol: number;
    sending: boolean;
    phase?: string;
    wait_reason?: string;
    cancel_reason?: string;
    error?: string;
    last_attempt_error?: string;
    last_attempt_round?: number;
    has_request_body: boolean;
    has_response_body: boolean;
    request_body_status?: string;
    response_body_status?: string;
    detail_revision: number;
}

// AttemptRecord 是服务端记录的单轮上游尝试完整轨迹。
export interface AttemptRecord {
    request_id: string;
    attempt_no: number;
    dispatch_cycle: number;
    group_id: number;
    group_name: string;
    group_mode?: GroupRouteMode;
    route_source?: RouteSource;
    group_config_version?: number;
    group_item_id: number;
    channel_id: number;
    channel_name: string;
    channel_model_id: number;
    target_model: string;
    channel_key_id: number;
    key_name: string;
    channel_grant_id: number;
    inbound_protocol: number;
    outbound_protocol: number;
    passthrough: boolean;
    streaming: boolean;
    started_at: string;
    committed_at?: string;
    finished_at?: string;
    duration_ms: number;
    status: string;
    failure_phase?: string;
    failure_class?: string;
    http_status?: number;
    error_summary?: string;
    error_detail?: string;
    is_probe?: boolean;
    attempt_budget?: number;
    attempts_used?: number;
    route_action?: string;
    decision_reason?: string;
    health_event_ids?: string[];
    upstream_outcome?: string;
    delivery_outcome?: string;
    cancel_reason?: string;
}

export interface RequestAttemptsResponse {
    request_id: string;
    omitted_count: number;
    attempts: AttemptRecord[];
}

export interface PayloadResponse {
    status: 'available' | 'partial' | 'truncated' | 'evicted' | 'empty' | string;
    content: string;
}

// RelayHealthEvent 是持久化的熔断、冷却、失效、探测与恢复历史事件。
export interface RelayHealthEvent {
    id: number;
    event_id: string;
    occurred_at: number;
    scope: 'node' | 'grant' | 'key' | string;
    event_type: string;
    previous_state: string;
    new_state: string;
    group_id: number;
    group_name: string;
    channel_id: number;
    channel_name: string;
    channel_model_id: number;
    target_model: string;
    channel_key_id: number;
    key_name: string;
    group_item_id: number;
    trigger_request_id: string;
    trigger_attempt_no: number;
    failure_class: string;
    decision_reason: string;
    http_status: number;
    error_summary: string;
    attempts_used: number;
    attempt_limit: number;
    distinct_failed_keys: number;
    available_keys: number;
    cooldown_until: number;
}

export interface HealthEventQueryParams {
    group_id?: number;
    channel_id?: number;
    channel_model_id?: number;
    channel_key_id?: number;
    scope?: string;
    event_type?: string;
    request_id?: string;
    limit?: number;
}

interface LogStreamEventPayload {
    instance_id: string;
    revision: number;
    items?: RelayLogOverview[];
    item?: RelayLogOverview;
    removed_ids?: string[];
}

// useClearLogs 清空已完成的内存请求日志，服务端会同步推送 cleared 事件。
export function useClearLogs() {
    return useMutation({
        mutationFn: () => apiRequest<null>('/api/v1/log/clear', { method: 'DELETE' }),
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: ['logs'] });
        },
    });
}

// useClearHealthEvents 独立清空持久化的熔断与健康事件历史（不影响当前正在生效的熔断或冷却状态）。
export function useClearHealthEvents() {
    return useMutation({
        mutationFn: () => apiRequest<null>('/api/v1/log/health-events', { method: 'DELETE' }),
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: ['health-events'] });
        },
    });
}

// useStopRequest 按是否提供轮次参数，中止单个轮次或整个请求。
export function useStopRequest() {
    return useMutation({
        mutationFn: ({ requestId, round }: { requestId: string; round?: number }) =>
            apiRequest<null>(`/api/v1/log/stop/${encodeURIComponent(requestId)}${round === undefined ? '' : `/${round}`}`, { method: 'POST' }),
    });
}

function removeLogQueryCache(requestIds: string[]) {
    for (const requestId of requestIds) {
        queryClient.removeQueries({ queryKey: ['logs', requestId] });
    }
}

// useLogs 订阅版本化日志概览流：snapshot 全量对齐、upsert 增量更新、removed/cleared 同步移除。
export function useLogs() {
    const [logs, setLogs] = useState<RelayLogOverview[]>([]);
    const [isLoading, setIsLoading] = useState(true);
    const [error, setError] = useState<Error | null>(null);
    const instanceIdRef = useRef<string>('');

    useEffect(() => {
        let disposed = false;
        let source: EventSource | null = null;
        let reconnectTimer: number | undefined;

        const connect = () => {
            if (disposed) return;
            source = new EventSource('./api/v1/log/overview/stream', { withCredentials: true });

            source.onopen = () => {
                setError(null);
                setIsLoading(false);
            };

            source.addEventListener('snapshot', (event) => {
                let payload: LogStreamEventPayload;
                try {
                    payload = JSON.parse((event as MessageEvent<string>).data) as LogStreamEventPayload;
                } catch {
                    setError(new Error('Invalid log snapshot'));
                    return;
                }
                if (instanceIdRef.current && payload.instance_id && instanceIdRef.current !== payload.instance_id) {
                    queryClient.removeQueries({ queryKey: ['logs'] });
                }
                instanceIdRef.current = payload.instance_id ?? '';
                setIsLoading(false);
                setError(null);
                setLogs(payload.items ?? []);
            });

            source.addEventListener('upsert', (event) => {
                let payload: LogStreamEventPayload;
                try {
                    payload = JSON.parse((event as MessageEvent<string>).data) as LogStreamEventPayload;
                } catch {
                    setError(new Error('Invalid log update'));
                    return;
                }
                const next = payload.item;
                if (!next) return;
                setIsLoading(false);
                setError(null);
                setLogs((current) => {
                    const index = current.findIndex((item) => item.request_id === next.request_id);
                    if (index >= 0) {
                        const updated = current.slice();
                        updated[index] = next;
                        return updated;
                    }
                    const position = current.findIndex((item) => item.id < next.id);
                    if (position < 0) return [...current, next];
                    return [...current.slice(0, position), next, ...current.slice(position)];
                });
            });

            const handleRemoval = (event: Event) => {
                let payload: LogStreamEventPayload;
                try {
                    payload = JSON.parse((event as MessageEvent<string>).data) as LogStreamEventPayload;
                } catch {
                    return;
                }
                const removed = payload.removed_ids ?? [];
                if (removed.length === 0) return;
                const removedSet = new Set(removed);
                removeLogQueryCache(removed);
                setLogs((current) => current.filter((item) => !removedSet.has(item.request_id)));
            };

            source.addEventListener('removed', handleRemoval);
            source.addEventListener('cleared', handleRemoval);

            source.addEventListener('resync', () => {
                source?.close();
                reconnectTimer = window.setTimeout(connect, 200);
            });

            source.onerror = () => {
                setIsLoading(false);
                setError(new Error('Log stream disconnected'));
            };
        };

        connect();

        return () => {
            disposed = true;
            if (reconnectTimer !== undefined) {
                window.clearTimeout(reconnectTimer);
            }
            source?.close();
        };
    }, []);

    return { logs, isLoading, error };
}

// useLogAttempts 在详情弹窗打开时拉取服务端保存的完整调度与重试尝试轨迹，并随 detailRevision 自动同步。
export function useLogAttempts(requestId: string, detailRevision: number, enabled: boolean) {
    return useQuery({
        queryKey: ['logs', requestId, 'attempts', detailRevision],
        queryFn: ({ signal }) => apiRequest<RequestAttemptsResponse>(`/api/v1/log/requests/${encodeURIComponent(requestId)}/attempts`, { signal }),
        enabled: enabled && Boolean(requestId),
        staleTime: 5_000,
        retry: false,
    });
}

// useLogRequestBody 在调用方启用时按需获取指定日志的请求体与采集状态。
export function useLogRequestBody(requestId: string, enabled: boolean) {
    return useQuery({
        queryKey: ['logs', requestId, 'request-body'],
        queryFn: ({ signal }) => apiRequest<PayloadResponse>(`/api/v1/log/request-body/${encodeURIComponent(requestId)}`, { signal }),
        enabled: enabled && Boolean(requestId),
        staleTime: 60_000,
        retry: false,
    });
}

// useLogResponseBody 在调用方启用时按需获取指定日志的响应体（含失败/取消时的部分响应）。
export function useLogResponseBody(requestId: string, detailRevision: number, enabled: boolean) {
    return useQuery({
        queryKey: ['logs', requestId, 'response-body', detailRevision],
        queryFn: ({ signal }) => apiRequest<PayloadResponse>(`/api/v1/log/response-body/${encodeURIComponent(requestId)}`, { signal }),
        enabled: enabled && Boolean(requestId),
        staleTime: 60_000,
        retry: false,
    });
}

// useHealthEvents 查询持久化的熔断、冷却、失效、探测与恢复事件历史。
export function useHealthEvents(params: HealthEventQueryParams, enabled = true) {
    const search = new URLSearchParams();
    if (params.group_id) search.set('group_id', String(params.group_id));
    if (params.channel_id) search.set('channel_id', String(params.channel_id));
    if (params.channel_model_id) search.set('channel_model_id', String(params.channel_model_id));
    if (params.channel_key_id) search.set('channel_key_id', String(params.channel_key_id));
    if (params.scope) search.set('scope', params.scope);
    if (params.event_type) search.set('event_type', params.event_type);
    if (params.request_id) search.set('request_id', params.request_id);
    if (params.limit) search.set('limit', String(params.limit));
    const queryStr = search.toString();

    return useQuery({
        queryKey: ['health-events', params],
        queryFn: ({ signal }) => apiRequest<RelayHealthEvent[]>(`/api/v1/log/health-events${queryStr ? `?${queryStr}` : ''}`, { signal }),
        enabled,
        refetchInterval: enabled ? 10_000 : false,
    });
}
