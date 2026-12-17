import type { GroupItemInput, GroupMatchRule } from '@/api/group';
import type { SelectedMember } from './ItemList';

export function memberInput({ channel_grant_id, automatic }: SelectedMember): GroupItemInput {
    return { channel_grant_id, automatic };
}

export function blankRule(): GroupMatchRule {
    return { match_regex: '', scope: 'all', channel_ids: [], key_ids: [] };
}

export function missingScope(rule: GroupMatchRule) {
    return rule.scope !== 'all' && !rule.channel_ids.length && !rule.key_ids.length;
}

// 已有成员保持原位置与手动/自动来源，按渠道授权顺序向末尾追加新命中项。
export function previewMembers(
    members: SelectedMember[],
    grants: Map<number, SelectedMember> | undefined,
    matchedIds: Set<number>,
    excludedIds: number[],
) {
    const excluded = new Set(excludedIds);
    const next: SelectedMember[] = [];
    const selected = new Set<number>();
    for (const member of members) {
        const id = member.channel_grant_id;
        const grant = grants?.get(id);
        if (grants && !grant) continue;
        if (member.automatic && (!matchedIds.has(id) || excluded.has(id))) continue;
        next.push(grant ? { ...grant, automatic: member.automatic } : member);
        selected.add(id);
    }
    for (const id of matchedIds) {
        if (selected.has(id) || excluded.has(id)) continue;
        const grant = grants?.get(id);
        if (grant) next.push({ ...grant, automatic: true });
    }
    return next;
}
