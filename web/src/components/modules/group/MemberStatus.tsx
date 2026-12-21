import { useEffect, useState } from 'react';
import { CircleCheck } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { Badge } from '@/components/ui/badge';
import { cn } from '@/lib/utils';
import type { Group } from '@/api/group';
import { getGroupRuntimeDeadline } from './utils';

interface MemberStatusProps {
    group: Group;
    channelModelId?: number;
    itemId?: number;
    channelKeyId?: number;
    protocols?: number;
    now: number;
    active?: boolean;
    activeClassName?: string;
}

// 一个列表共用时钟；手动模式的凭据冷却也刷新，到最后一个期限后停止。
export function useRuntimeClock(source?: Group | Group[]) {
    const [now, setNow] = useState(() => Date.now());
    const groups = source === undefined ? [] : Array.isArray(source) ? source : [source];
    const lastDeadline = groups.reduce((deadline, group) => Math.max(deadline, getGroupRuntimeDeadline(group)), 0);

    useEffect(() => {
        if (!lastDeadline) return;
        let timer = 0;
        const tick = () => {
            const next = Date.now();
            setNow(next);
            if (next >= lastDeadline) window.clearInterval(timer);
        };
        const immediate = window.setTimeout(tick, 0);
        if (Date.now() < lastDeadline) timer = window.setInterval(tick, 1000);
        return () => {
            window.clearTimeout(immediate);
            window.clearInterval(timer);
        };
    }, [lastDeadline]);

    return now;
}

export function MemberStatus({ group, channelModelId, itemId, channelKeyId, protocols, now, active = false, activeClassName }: MemberStatusProps) {
    const t = useTranslations('group.card');
    const nodeCooldownUntil = group.mode === 'failover' && channelModelId !== undefined
        ? group.runtime.node_cooldowns?.[channelModelId] ?? 0 : 0;
    const health = channelKeyId === undefined ? undefined : group.runtime.key_health?.[channelKeyId];
    const cooldownUntil = Math.max(health?.status === 'cooling' ? health.cooldown_until : 0,
        itemId === undefined ? 0 : group.runtime.cooldowns?.[itemId] ?? 0);
    const affinityUntil = group.mode === 'failover' && active ? group.runtime.affinity_until : 0;
    let label: string | undefined;
    let tone: 'orange' | 'red' | 'cyan' = 'orange';
    if (protocols === 0) { label = t('missingProtocol'); tone = 'red'; }
    else if (nodeCooldownUntil > now) label = t('circuitOpen', { seconds: Math.ceil((nodeCooldownUntil - now) / 1000) });
    else if (health?.status === 'invalid') { label = t('invalid'); tone = 'red'; }
    else if (cooldownUntil > now) label = t('cooling', { seconds: Math.ceil((cooldownUntil - now) / 1000) });
    else if (affinityUntil > now) { label = t('affinity', { seconds: Math.ceil((affinityUntil - now) / 1000) }); tone = 'cyan'; }

    if (label) return (
        <Badge variant="outline" className={cn('shrink-0 px-1.5 py-0 text-[10px] font-medium',
            tone === 'red' ? 'border-destructive/30 bg-destructive/10 text-destructive'
                : tone === 'cyan' ? 'border-cyan-500/30 bg-cyan-500/10 text-cyan-600 dark:text-cyan-400'
                    : 'border-orange-500/30 bg-orange-500/10 text-orange-600 dark:text-orange-400')}>
            {label}
        </Badge>
    );
    return active ? (
        <span aria-hidden="true" className={cn('inline-flex shrink-0 text-primary', activeClassName)}>
            <CircleCheck className="size-4" />
        </span>
    ) : null;
}
