import type { Group, GroupItemInput, GroupKeyStrategy, GroupMatchRule } from '@/api/group';
import type { SelectedMember } from './ItemList';

export type RuntimeGroup = Pick<Group, 'runtime' | 'mode' | 'key_strategy'>;

export type MemberNode = {
    key: string;
    channel_model_id: number;
    channel_id: number;
    channel_name: string;
    model_name: string;
    members: SelectedMember[];
    automatic: 'all' | 'mixed' | 'manual';
};

export const memberNodeKey = (member: SelectedMember) => member.channel_model_id > 0
    ? String(member.channel_model_id)
    : `${member.channel_id}:${member.name}`;

// 与 Relay orderedNodes 一致：首次出现决定节点位置，节点内沿用成员顺序。
export function aggregateMembers(members: SelectedMember[]): MemberNode[] {
    const nodes = new Map<string, MemberNode>();
    for (const member of members) {
        const key = memberNodeKey(member);
        let node = nodes.get(key);
        if (!node) {
            node = { key, channel_model_id: member.channel_model_id, channel_id: member.channel_id,
                channel_name: member.channel_name, model_name: member.name, members: [],
                automatic: member.automatic ? 'all' : 'manual' };
            nodes.set(key, node);
        } else if ((node.automatic === 'all' && !member.automatic) || (node.automatic === 'manual' && member.automatic)) {
            node.automatic = 'mixed';
        }
        node.members.push(member);
    }
    return [...nodes.values()];
}

export function flattenNodes(nodes: MemberNode[]): SelectedMember[] {
    return nodes.flatMap((node) => node.members);
}

// 批量加入已有节点末尾，保持节点之间的优先级，也保留批次内的凭据顺序。
export function insertMembers(members: SelectedMember[], additions: SelectedMember[]): SelectedMember[] {
    const next = [...members];
    const selected = new Set(members.map((member) => member.id));
    for (const member of additions) {
        if (selected.has(member.id)) continue;
        const key = memberNodeKey(member);
        let index = next.length;
        for (let i = 0; i < next.length; i++) {
            if (memberNodeKey(next[i]) !== key) continue;
            index = i + 1;
            while (index < next.length && memberNodeKey(next[index]) === key) index++;
            break;
        }
        next.splice(index, 0, member);
        selected.add(member.id);
    }
    return next;
}

export function getMemberRuntimeState(member: SelectedMember, group: Pick<Group, 'runtime'>, now: number) {
    const health = group.runtime.key_health?.[member.channel_key_id];
    const grantCooldownUntil = member.item_id === undefined ? 0 : (group.runtime.cooldowns?.[member.item_id] ?? 0);
    const grantDetail = member.item_id === undefined ? undefined : group.runtime.cooldown_details?.[member.item_id];
    const cooldownUntil = Math.max(health?.status === 'cooling' ? health.cooldown_until : 0, grantCooldownUntil);
    const status: 'disabled' | 'invalid' | 'cooling' | 'ok' = !member.enabled ? 'disabled' : health?.status === 'invalid' ? 'invalid'
        : cooldownUntil > now ? 'cooling' : 'ok';
    const canReset = member.enabled && (health?.status === 'invalid'
        || (health?.status === 'cooling' && health.cooldown_until > now));
    const reason = health?.reason || grantDetail?.error_summary || grantDetail?.decision_reason;
    return { status, cooldownUntil, reason, canReset };
}

// getNodeKeyPointer 计算节点内最近实际调度的凭据与下一次调度会选中的凭据。
// 轮询从 rr_cursor 指向的下标开始找第一个可用凭据，主备从列表头部开始找。
export function getNodeKeyPointer(
    node: MemberNode,
    group: Pick<Group, 'runtime' | 'mode'>,
    now: number,
    strategy: GroupKeyStrategy,
) {
    const { runtime } = group;
    if (group.mode === 'manual' && runtime.current_model_id !== node.channel_model_id) {
        return { currentItemId: undefined, nextItemId: undefined, cursorIndex: undefined, inactive: true };
    }
    const currentItemId = runtime.current_item_id && node.members.some((member) => member.item_id === runtime.current_item_id)
        ? runtime.current_item_id : undefined;
    const total = node.members.length;
    if (!total) return { currentItemId, nextItemId: undefined, cursorIndex: undefined, inactive: false };
    const cursorIndex = strategy === 'round_robin' ? (runtime.rr_cursor?.[node.channel_model_id] ?? 0) % total : undefined;
    const start = cursorIndex ?? 0;
    let nextItemId: number | undefined;
    for (let i = 0; i < total; i++) {
        const member = node.members[(start + i) % total];
        if (member.item_id === undefined) continue;
        if (getMemberRuntimeState(member, group, now).status === 'ok') {
            nextItemId = member.item_id;
            break;
        }
    }
    return { currentItemId, nextItemId, cursorIndex, inactive: false };
}

export function getNodeRuntimeStats(node: MemberNode, group: Group, now: number) {
    const stats = { total: node.members.length, available: 0, cooling: 0, invalid: 0, disabled: 0 };
    for (const member of node.members) {
        const { status } = getMemberRuntimeState(member, group, now);
        if (status === 'ok') stats.available++;
        else stats[status]++;
    }
    const isActive = group.runtime.current_model_id > 0
        ? group.runtime.current_model_id === node.channel_model_id
        : node.members.some((member) => member.item_id !== undefined && member.item_id === group.runtime.current_item_id);
    return { ...stats, isActive,
        nodeCooldownUntil: group.mode === 'failover' ? (group.runtime.node_cooldowns?.[node.channel_model_id] ?? 0) : 0,
        affinityUntil: group.mode === 'failover' && isActive ? group.runtime.affinity_until : 0 };
}

export function getGroupRuntimeDeadline(group: Group): number {
    const { runtime } = group;
    return Math.max(0, ...Object.values(runtime.cooldowns ?? {}),
        ...Object.values(runtime.key_health ?? {}).map((health) => health.cooldown_until),
        ...(group.mode === 'failover' ? [runtime.affinity_until, ...Object.values(runtime.node_cooldowns ?? {})] : []));
}

export function memberInput({ channel_grant_id, automatic }: SelectedMember): GroupItemInput {
    return { channel_grant_id, automatic };
}

export function blankRule(): GroupMatchRule {
    return { match_regex: '', scope: 'all', channel_ids: [], key_ids: [] };
}

export function missingScope(rule: GroupMatchRule) {
    return rule.scope !== 'all' && !rule.channel_ids.length && !rule.key_ids.length;
}

export function previewMembers(
    members: SelectedMember[], grants: Map<number, SelectedMember> | undefined,
    matchedIds: Set<number>, excludedIds: number[],
) {
    const excluded = new Set(excludedIds);
    const next: SelectedMember[] = [];
    const selected = new Set<number>();
    for (const member of members) {
        const id = member.channel_grant_id;
        const grant = grants?.get(id);
        if (grants && !grant) continue;
        if (member.automatic && (!matchedIds.has(id) || excluded.has(id))) continue;
        next.push(grant ? { ...member, ...grant, automatic: member.automatic } : member);
        selected.add(id);
    }
    const additions: SelectedMember[] = [];
    for (const id of matchedIds) {
        if (selected.has(id) || excluded.has(id)) continue;
        const grant = grants?.get(id);
        if (grant) additions.push({ ...grant, automatic: true });
    }
    return insertMembers(next, additions);
}
