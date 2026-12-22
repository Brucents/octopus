import { useMemo, useState } from 'react';
import { Activity, AlertTriangle, CheckCircle2, Clock, Loader2, RefreshCw, Search, ShieldAlert } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { type RelayHealthEvent, useHealthEvents } from '@/api/log';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { CopyIconButton } from '@/components/common/CopyButton';
import { cn } from '@/lib/utils';

function formatEventTime(ms: number) {
    if (!ms) return '--';
    const date = new Date(ms);
    if (Number.isNaN(date.getTime())) return '--';
    const month = String(date.getMonth() + 1).padStart(2, '0');
    const day = String(date.getDate()).padStart(2, '0');
    const time = date.toLocaleTimeString(undefined, {
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        hour12: false,
    });
    return `${month}-${day} ${time}`;
}

function eventTone(eventType: string): 'red' | 'orange' | 'green' | 'cyan' {
    switch (eventType) {
        case 'circuit_open':
        case 'probe_failed':
        case 'key_invalid':
            return 'red';
        case 'key_cooling':
        case 'grant_cooldown':
            return 'orange';
        case 'probe_recovered':
        case 'key_recovered':
        case 'key_reset':
        case 'grant_recovered':
            return 'green';
        default:
            return 'cyan';
    }
}

export function HealthEventsPanel() {
    const t = useTranslations('log.health');
    const tCommon = useTranslations('common');
    const [scope, setScope] = useState<'all' | 'node' | 'grant' | 'key'>('all');
    const [search, setSearch] = useState('');
    const { data, isLoading, isFetching, error, refetch } = useHealthEvents(
        { scope: scope === 'all' ? undefined : scope, limit: 200 },
        true,
    );

    const events = useMemo(() => {
        const list = data ?? [];
        const q = search.trim().toLowerCase();
        if (!q) return list;
        return list.filter((event) =>
            event.group_name.toLowerCase().includes(q)
            || event.channel_name.toLowerCase().includes(q)
            || event.target_model.toLowerCase().includes(q)
            || event.key_name.toLowerCase().includes(q)
            || event.error_summary.toLowerCase().includes(q)
            || event.trigger_request_id.toLowerCase().includes(q)
            || event.decision_reason.toLowerCase().includes(q)
        );
    }, [data, search]);

    const formatType = (type: string) => {
        const keyMap: Record<string, string> = {
            circuit_open: t('types.circuitOpen'),
            probe_started: t('types.probeStarted'),
            probe_failed: t('types.probeFailed'),
            probe_recovered: t('types.probeRecovered'),
            grant_cooldown: t('types.grantCooldown'),
            grant_recovered: t('types.grantRecovered'),
            key_invalid: t('types.keyInvalid'),
            key_cooling: t('types.keyCooling'),
            key_recovered: t('types.keyRecovered'),
            key_reset: t('types.keyReset'),
        };
        return keyMap[type] ?? type;
    };

    const formatReason = (reason: string) => {
        const reasonMap: Record<string, string> = {
            node_attempts_exhausted: t('reasons.nodeAttemptsExhausted'),
            no_healthy_credentials: t('reasons.noHealthyCredentials'),
            distinct_key_failures: t('reasons.distinctKeyFailures'),
            probe_failed: t('reasons.probeFailed'),
            probe_succeeded: t('reasons.probeSucceeded'),
            cooldown_elapsed_probe: t('reasons.cooldownElapsedProbe'),
            grant_access_error: t('reasons.grantAccessError'),
            key_invalid: t('reasons.keyInvalid'),
            key_rate_limited_or_quota: t('reasons.keyCooling'),
            request_succeeded: t('reasons.requestSucceeded'),
            cooldown_expired: t('reasons.cooldownExpired'),
            manual_reset: t('reasons.manualReset'),
            credential_replaced: t('reasons.credentialReplaced'),
        };
        return reasonMap[reason] ?? reason;
    };

    const renderEventCard = (event: RelayHealthEvent) => {
        const tone = eventTone(event.event_type);
        const targetLabel = [event.channel_name, event.target_model, event.key_name].filter(Boolean).join(' · ') || '-';
        return (
            <div key={event.event_id} className="rounded-2xl border border-border bg-card p-3.5 text-xs space-y-2">
                <div className="flex flex-wrap items-center gap-2">
                    <span className="inline-flex items-center gap-1 tabular-nums text-muted-foreground">
                        <Clock className="size-3.5" />
                        {formatEventTime(event.occurred_at)}
                    </span>
                    <Badge
                        variant="outline"
                        className={cn(
                            'px-1.5 py-0 text-[11px] font-medium',
                            tone === 'red' && 'border-destructive/30 bg-destructive/10 text-destructive-text',
                            tone === 'orange' && 'border-orange-500/30 bg-orange-500/10 text-orange-600 dark:text-orange-400',
                            tone === 'green' && 'border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400',
                            tone === 'cyan' && 'border-cyan-500/30 bg-cyan-500/10 text-cyan-600 dark:text-cyan-400',
                        )}
                    >
                        {tone === 'green' ? <CheckCircle2 className="mr-1 size-3" /> : tone === 'red' ? <ShieldAlert className="mr-1 size-3" /> : <AlertTriangle className="mr-1 size-3" />}
                        {formatType(event.event_type)}
                    </Badge>
                    {event.group_name && (
                        <Badge variant="secondary" className="px-1.5 py-0 text-[11px]">
                            {event.group_name}
                        </Badge>
                    )}
                    <span className="font-semibold text-foreground">{targetLabel}</span>
                    {event.http_status > 0 && (
                        <Badge variant="outline" className="px-1.5 py-0 text-[10px] tabular-nums">
                            HTTP {event.http_status}
                        </Badge>
                    )}
                    {event.decision_reason && (
                        <span className="text-muted-foreground">
                            {formatReason(event.decision_reason)}
                        </span>
                    )}
                    {event.error_summary && (
                        <CopyIconButton
                            text={event.error_summary}
                            className="ml-auto p-1 rounded-md text-muted-foreground hover:text-foreground hover:bg-muted transition-colors"
                            copyIconClassName="size-3.5"
                            checkIconClassName="size-3.5"
                        />
                    )}
                </div>

                {(event.attempts_used > 0 || event.distinct_failed_keys > 0 || event.trigger_request_id) && (
                    <div className="flex flex-wrap items-center gap-3 text-[11px] text-muted-foreground">
                        {event.attempts_used > 0 && (
                            <span className="tabular-nums">
                                {t('attemptsMeta', { used: event.attempts_used, limit: event.attempt_limit || event.attempts_used })}
                            </span>
                        )}
                        {event.distinct_failed_keys > 0 && (
                            <span className="tabular-nums">
                                {t('failedKeysMeta', { failed: event.distinct_failed_keys, available: event.available_keys })}
                            </span>
                        )}
                        {event.trigger_request_id && (
                            <span className="font-mono text-[10px]">
                                {event.trigger_request_id}
                                {event.trigger_attempt_no > 0 ? ` #${event.trigger_attempt_no}` : ''}
                            </span>
                        )}
                    </div>
                )}

                {event.error_summary && (
                    <div className="rounded-xl border border-destructive/20 bg-destructive/5 px-2.5 py-2 text-[11px] leading-relaxed text-destructive-text whitespace-pre-wrap break-words">
                        {event.error_summary}
                    </div>
                )}
            </div>
        );
    };

    return (
        <div className="flex h-full min-h-0 flex-col gap-3">
            <div className="flex flex-wrap items-center gap-2 shrink-0">
                <div className="flex max-w-full flex-wrap items-center gap-1 rounded-xl border border-border bg-card p-1">
                    {(['all', 'node', 'grant', 'key'] as const).map((item) => (
                        <Button
                            key={item}
                            type="button"
                            size="xs"
                            variant={scope === item ? 'secondary' : 'ghost'}
                            onClick={() => setScope(item)}
                            className="rounded-lg text-xs"
                        >
                            {t(`scopes.${item}`)}
                        </Button>
                    ))}
                </div>
                <div className="relative flex-1 min-w-40 max-w-xs">
                    <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" />
                    <Input
                        value={search}
                        onChange={(event) => setSearch(event.target.value)}
                        placeholder={t('searchPlaceholder')}
                        className="h-8 rounded-xl pl-8 text-xs"
                    />
                </div>
                <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => void refetch()}
                    disabled={isFetching}
                    className="ml-auto h-8 rounded-xl text-xs"
                >
                    <RefreshCw className={cn('mr-1.5 size-3.5', isFetching && 'animate-spin')} />
                    {t('refresh')}
                </Button>
            </div>

            {isLoading ? (
                <div className="flex flex-1 items-center justify-center pb-24 md:pb-4">
                    <Loader2 className="size-6 animate-spin text-muted-foreground" />
                </div>
            ) : error ? (
                <div className="flex flex-1 flex-col items-center justify-center gap-2 pb-24 text-xs text-destructive-text md:pb-4">
                    <AlertTriangle className="size-5" />
                    <span>{t('loadFailed')}</span>
                    <Button type="button" variant="outline" size="sm" className="h-7 rounded-lg text-xs" onClick={() => void refetch()}>
                        {tCommon('retry')}
                    </Button>
                </div>
            ) : events.length === 0 ? (
                <div className="flex flex-1 flex-col items-center justify-center gap-3 pb-24 text-muted-foreground md:pb-4">
                    <Activity className="size-8" />
                    <span className="text-sm">{(data?.length ?? 0) > 0 && search.trim() ? tCommon('noMatches') : t('empty')}</span>
                </div>
            ) : (
                <div className="min-h-0 flex-1 overflow-y-auto space-y-2.5 pb-24 pr-1 md:pb-4">
                    {events.map(renderEventCard)}
                </div>
            )}
        </div>
    );
}
