import { useState } from 'react';
import { useTranslations } from 'use-intl';
import { toast } from 'sonner';
import type { Group } from '@/api/group';
import { useResetKeyHealth } from '@/api/channel';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { cn } from '@/lib/utils';
import { getMemberRuntimeState, getNodeRuntimeStats, type MemberNode } from './utils';

export function PoolHealthBadge({ available, total, invalid, cooling }: {
    available: number; total: number; invalid: number; cooling: number;
}) {
    return <Badge variant="outline" className={cn('shrink-0 px-1.5 py-0 text-[10px] tabular-nums',
        invalid > 0 || available === 0 ? 'border-destructive/30 bg-destructive/10 text-destructive-text'
            : cooling > 0 ? 'border-orange-500/30 bg-orange-500/10 text-orange-600 dark:text-orange-400'
                : 'border-border/60 bg-muted/40 text-muted-foreground')}>
        {available}/{total}
    </Badge>;
}

export function KeyHealthPopover({ node, group, now }: { node: MemberNode; group: Group; now: number }) {
    const t = useTranslations('group.pool');
    const resetHealth = useResetKeyHealth();
    const stats = getNodeRuntimeStats(node, group, now);
    const issues = stats.invalid + stats.cooling;
    const [abnormalOnly, setAbnormalOnly] = useState(issues > 0);
    const [search, setSearch] = useState('');
    const rank = { invalid: 0, cooling: 1, ok: 2, disabled: 3 };
    const rows = node.members.map((member) => ({ member, ...getMemberRuntimeState(member, group, now) }))
        .filter(({ member, status }) => (!abnormalOnly || status === 'invalid' || status === 'cooling')
            && member.key_name.toLowerCase().includes(search.trim().toLowerCase()))
        .sort((a, b) => rank[a.status] - rank[b.status]);

    return (
        <Popover onOpenChange={(open) => { if (open) { setAbnormalOnly(issues > 0); setSearch(''); } }}>
            <PopoverTrigger asChild>
                <button type="button" className="shrink-0 rounded-full transition-opacity hover:opacity-75"
                    aria-label={t('healthSummary', { available: stats.available, total: stats.total })}
                    onClick={(event) => event.stopPropagation()}>
                    <PoolHealthBadge {...stats} />
                </button>
            </PopoverTrigger>
            <PopoverContent align="end" className="w-72 rounded-xl p-2" onClick={(event) => event.stopPropagation()}>
                <div className="mb-2 flex items-start gap-2 px-1">
                    <p className="min-w-0 flex-1 truncate text-xs font-medium" title={node.channel_name + ' · ' + node.model_name}>
                        {node.channel_name} · {node.model_name}
                    </p>
                    <Badge variant="secondary" className="shrink-0 px-1.5 py-0 text-[10px]">
                        {t(group.key_strategy === 'round_robin' ? 'roundRobin' : 'priority')}
                    </Badge>
                </div>
                <div className="mb-2 flex gap-1">
                    <Button type="button" size="xs" variant={abnormalOnly ? 'secondary' : 'ghost'} aria-pressed={abnormalOnly}
                        onClick={() => setAbnormalOnly(true)}>{t('abnormal', { count: issues })}</Button>
                    <Button type="button" size="xs" variant={!abnormalOnly ? 'secondary' : 'ghost'} aria-pressed={!abnormalOnly}
                        onClick={() => setAbnormalOnly(false)}>{t('all', { count: stats.total })}</Button>
                </div>
                {stats.total > 8 && <Input value={search} onChange={(event) => setSearch(event.target.value)}
                    aria-label={t('searchKeys')} placeholder={t('searchKeys')} className="mb-2 h-7 rounded-lg text-xs" />}
                <div className="max-h-56 overflow-y-auto">
                    {!rows.length && <p className="p-3 text-center text-xs text-muted-foreground">{t('empty')}</p>}
                    {rows.map(({ member, status, cooldownUntil, reason, canReset }) => {
                        const label = status === 'cooling' ? t('cooling', { seconds: Math.ceil((cooldownUntil - now) / 1000) }) : t(status);
                        return (
                            <div key={member.id} className="flex min-h-8 items-center gap-2 rounded-lg px-1.5 py-1 text-xs hover:bg-muted/50">
                                <span aria-hidden="true" className={cn('size-1.5 shrink-0 rounded-full', status === 'invalid' ? 'bg-destructive'
                                    : status === 'cooling' ? 'bg-orange-500' : status === 'disabled' ? 'bg-muted-foreground/40' : 'bg-green-500')} />
                                <span className="min-w-0 flex-1 truncate" title={member.key_name}>{member.key_name}</span>
                                <Tooltip>
                                    <TooltipTrigger asChild>
                                        <span tabIndex={reason ? 0 : undefined} className={cn('shrink-0 text-[10px]', reason ? 'cursor-help' : '',
                                            status === 'invalid' ? 'text-destructive-text' : status === 'cooling' ? 'text-orange-600 dark:text-orange-400' : 'text-muted-foreground')}>
                                            {label}
                                        </span>
                                    </TooltipTrigger>
                                    <TooltipContent className="max-w-64 break-words">{reason || label}</TooltipContent>
                                </Tooltip>
                                {canReset && <Button type="button" size="xs" variant="ghost" className="h-6 px-1.5 text-[10px]"
                                    disabled={resetHealth.isPending || !member.channel_key_id}
                                    aria-label={t('restoreNamed', { name: member.key_name })}
                                    onClick={() => resetHealth.mutate(member.channel_key_id, {
                                        onSuccess: () => toast.success(t('restored')),
                                        onError: (error) => toast.error(t('restoreFailed'), { description: error.message }),
                                    })}>{t('restore')}</Button>}
                            </div>
                        );
                    })}
                </div>
            </PopoverContent>
        </Popover>
    );
}
