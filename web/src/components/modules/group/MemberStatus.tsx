import { useEffect, useState } from 'react';
import { CircleCheck } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { Badge } from '@/components/ui/badge';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { cn } from '@/lib/utils';
import type { CooldownDetail, Group } from '@/api/group';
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

function formatDecisionReason(reason: string | undefined, t: ReturnType<typeof useTranslations<'group.card'>>): string {
    switch (reason) {
        case 'node_attempts_exhausted':
            return t('reasonNodeAttemptsExhausted');
        case 'no_healthy_credentials':
            return t('reasonNoHealthyCredentials');
        case 'distinct_key_failures':
            return t('reasonDistinctKeyFailures');
        case 'probe_failed':
            return t('reasonProbeFailed');
        case 'grant_access_error':
            return t('reasonGrantAccessError');
        default:
            return reason || '';
    }
}

function renderCooldownTooltip(
    detail: CooldownDetail | undefined,
    fallbackReason: string | undefined,
    t: ReturnType<typeof useTranslations<'group.card'>>,
) {
    if (!detail && !fallbackReason) return null;
    const reasonLabel = formatDecisionReason(detail?.decision_reason, t);
    return (
        <div className="space-y-1 text-left">
            {reasonLabel && (
                <div className="font-medium">
                    {reasonLabel}
                    {detail?.http_status ? ` (HTTP ${detail.http_status})` : ''}
                </div>
            )}
            {(detail?.error_summary || fallbackReason) && (
                <div className="max-w-72 break-words text-[11px] opacity-90">
                    {detail?.error_summary || fallbackReason}
                </div>
            )}
            {detail?.trigger_request_id && (
                <div className="font-mono text-[10px] opacity-75">
                    {detail.trigger_request_id}
                    {detail.trigger_attempt_no ? ` #${detail.trigger_attempt_no}` : ''}
                </div>
            )}
        </div>
    );
}

export function MemberStatus({ group, channelModelId, itemId, channelKeyId, protocols, now, active = false, activeClassName }: MemberStatusProps) {
    const t = useTranslations('group.card');
    const nodeCooldownUntil = group.mode === 'failover' && channelModelId !== undefined
        ? group.runtime.node_cooldowns?.[channelModelId] ?? 0 : 0;
    const nodeCooldownDetail = group.mode === 'failover' && channelModelId !== undefined
        ? group.runtime.node_cooldown_details?.[channelModelId] : undefined;
    const isProbing = group.mode === 'failover' && channelModelId !== undefined && group.runtime.probe_model_id === channelModelId;
    const health = channelKeyId === undefined ? undefined : group.runtime.key_health?.[channelKeyId];
    const grantCooldownUntil = itemId === undefined ? 0 : group.runtime.cooldowns?.[itemId] ?? 0;
    const grantCooldownDetail = itemId === undefined ? undefined : group.runtime.cooldown_details?.[itemId];
    const cooldownUntil = Math.max(health?.status === 'cooling' ? health.cooldown_until : 0, grantCooldownUntil);
    const affinityUntil = group.mode === 'failover' && active ? group.runtime.affinity_until : 0;

    let label: string | undefined;
    let tone: 'orange' | 'red' | 'cyan' = 'orange';
    let tooltipContent: React.ReactNode = null;

    if (protocols === 0) {
        label = t('missingProtocol');
        tone = 'red';
    } else if (isProbing) {
        label = t('probing');
        tone = 'cyan';
        tooltipContent = renderCooldownTooltip(nodeCooldownDetail, undefined, t);
    } else if (nodeCooldownUntil > now) {
        label = t('circuitOpen', { seconds: Math.ceil((nodeCooldownUntil - now) / 1000) });
        tooltipContent = renderCooldownTooltip(nodeCooldownDetail, undefined, t);
    } else if (nodeCooldownUntil > 0) {
        // 冷却倒计时已归零但尚未通过恢复探测，避免误判为已完全恢复。
        label = t('awaitingProbe');
        tone = 'orange';
        tooltipContent = renderCooldownTooltip(nodeCooldownDetail, undefined, t);
    } else if (health?.status === 'invalid') {
        label = t('invalid');
        tone = 'red';
        tooltipContent = renderCooldownTooltip(undefined, health.reason, t);
    } else if (cooldownUntil > now) {
        label = t('cooling', { seconds: Math.ceil((cooldownUntil - now) / 1000) });
        tooltipContent = renderCooldownTooltip(grantCooldownDetail, health?.reason, t);
    } else if (affinityUntil > now) {
        label = t('affinity', { seconds: Math.ceil((affinityUntil - now) / 1000) });
        tone = 'cyan';
    }

    if (label) {
        const badge = (
            <Badge variant="outline" className={cn('shrink-0 px-1.5 py-0 text-[10px] font-medium',
                tooltipContent && 'cursor-help',
                tone === 'red' ? 'border-destructive/30 bg-destructive/10 text-destructive-text'
                    : tone === 'cyan' ? 'border-cyan-500/30 bg-cyan-500/10 text-cyan-600 dark:text-cyan-400'
                        : 'border-orange-500/30 bg-orange-500/10 text-orange-600 dark:text-orange-400')}>
                {label}
            </Badge>
        );
        if (!tooltipContent) return badge;
        return (
            <Tooltip>
                <TooltipTrigger asChild onClick={(event) => event.stopPropagation()}>
                    <span tabIndex={0} className="inline-flex shrink-0">{badge}</span>
                </TooltipTrigger>
                <TooltipContent className="max-w-80">{tooltipContent}</TooltipContent>
            </Tooltip>
        );
    }
    return active ? (
        <span aria-hidden="true" className={cn('inline-flex shrink-0 text-primary', activeClassName)}>
            <CircleCheck className="size-4" />
        </span>
    ) : null;
}
