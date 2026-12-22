import { useMemo, useState } from 'react';
import { Activity, Loader2, Logs, RefreshCw, Search } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { useHealthEvents, useLogs } from '@/api/log';
import { VirtualizedGrid } from '@/components/common/VirtualizedGrid';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { cn } from '@/lib/utils';
import { LogCard } from './Item';
import { HealthEventsPanel } from './HealthEventsPanel';

type LogFilter = 'all' | 'retried' | 'failed' | 'active';
type HealthEventScope = 'all' | 'node' | 'grant' | 'key';

const HEALTH_EVENT_SCOPES: readonly HealthEventScope[] = ['all', 'node', 'grant', 'key'];

// Log 展示进程内请求概览流及持久化的熔断/健康事件历史。
export function Log() {
    const t = useTranslations('log');
    const [view, setView] = useState<'requests' | 'health'>('requests');
    const [filter, setFilter] = useState<LogFilter>('all');
    const [requestSearch, setRequestSearch] = useState('');
    const [healthScope, setHealthScope] = useState<HealthEventScope>('all');
    const [healthSearch, setHealthSearch] = useState('');
    const { logs, isLoading, error } = useLogs();
    const {
        data: healthEventsData,
        isLoading: healthLoading,
        isFetching: healthFetching,
        error: healthError,
        refetch: refetchHealthEvents,
    } = useHealthEvents(
        { scope: healthScope === 'all' ? undefined : healthScope, limit: 200 },
        view === 'health',
    );

    const filteredLogs = useMemo(() => {
        const q = requestSearch.trim().toLowerCase();
        const modeLabels: Record<string, string> = {
            manual: t('card.modeManual').toLowerCase(),
            failover: t('card.modeFailover').toLowerCase(),
        };
        const sourceLabels: Record<string, string> = {
            primary: t('card.routeSourcePrimary').toLowerCase(),
            failover: t('card.routeSourceFailover').toLowerCase(),
            affinity: t('card.routeSourceAffinity').toLowerCase(),
            probe: t('card.routeSourceProbe').toLowerCase(),
        };
        return logs.filter((log) => {
            if (filter === 'retried' && log.failed_attempt_count === 0) return false;
            if (filter === 'failed' && log.status !== 'failed' && log.status !== 'canceled') return false;
            if (filter === 'active' && log.status !== 'running' && log.status !== 'committed') return false;
            if (!q) return true;
            return log.model.toLowerCase().includes(q)
                || log.target_model.toLowerCase().includes(q)
                || log.target_channel_key.toLowerCase().includes(q)
                || log.api_key_name.toLowerCase().includes(q)
                || log.request_id.toLowerCase().includes(q)
                || (log.group_mode ?? '').toLowerCase().includes(q)
                || (log.group_mode ? (modeLabels[log.group_mode] ?? '').includes(q) : false)
                || (log.route_source ?? '').toLowerCase().includes(q)
                || (log.route_source ? (sourceLabels[log.route_source] ?? '').includes(q) : false)
                || (log.error ?? '').toLowerCase().includes(q)
                || (log.last_attempt_error ?? '').toLowerCase().includes(q);
        });
    }, [logs, filter, requestSearch, t]);

    const filteredHealthEvents = useMemo(() => {
        const list = healthEventsData ?? [];
        const q = healthSearch.trim().toLowerCase();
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
    }, [healthEventsData, healthSearch]);

    const retriedCount = useMemo(() => logs.filter((item) => item.failed_attempt_count > 0).length, [logs]);
    const failedCount = useMemo(() => logs.filter((item) => item.status === 'failed' || item.status === 'canceled').length, [logs]);

    const searchValue = view === 'requests' ? requestSearch : healthSearch;
    const searchPlaceholder = view === 'requests' ? t('list.searchPlaceholder') : t('health.searchPlaceholder');

    return (
        <div className="flex h-full min-h-0 flex-col gap-3">
            <div className="flex flex-wrap items-center gap-2 shrink-0 min-h-[34px]">
                <div className="flex items-center gap-1 rounded-xl border border-border bg-card p-1">
                    <Button
                        type="button"
                        size="xs"
                        variant={view === 'requests' ? 'secondary' : 'ghost'}
                        onClick={() => setView('requests')}
                        className="rounded-lg text-xs"
                    >
                        <Logs className="mr-1.5 size-3.5" />
                        {t('views.requests')}
                    </Button>
                    <Button
                        type="button"
                        size="xs"
                        variant={view === 'health' ? 'secondary' : 'ghost'}
                        onClick={() => setView('health')}
                        className="rounded-lg text-xs"
                    >
                        <Activity className="mr-1.5 size-3.5" />
                        {t('views.healthEvents')}
                    </Button>
                </div>

                {view === 'health' && (
                    <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() => void refetchHealthEvents()}
                        disabled={healthFetching}
                        className="ml-auto h-8 rounded-xl text-xs"
                    >
                        <RefreshCw className={cn('mr-1.5 size-3.5', healthFetching && 'animate-spin')} />
                        {t('health.refresh')}
                    </Button>
                )}
            </div>

            <div className="flex flex-wrap items-center gap-2 shrink-0">
                <div className="flex max-w-full flex-wrap items-center gap-1 rounded-xl border border-border bg-card p-1">
                    {view === 'requests' ? (
                        <>
                            <Button type="button" size="xs" variant={filter === 'all' ? 'secondary' : 'ghost'} onClick={() => setFilter('all')} className="rounded-lg text-xs">
                                {t('filters.all')} ({logs.length})
                            </Button>
                            <Button type="button" size="xs" variant={filter === 'retried' ? 'secondary' : 'ghost'} onClick={() => setFilter('retried')} className="rounded-lg text-xs">
                                {t('filters.retried')} ({retriedCount})
                            </Button>
                            <Button type="button" size="xs" variant={filter === 'failed' ? 'secondary' : 'ghost'} onClick={() => setFilter('failed')} className="rounded-lg text-xs">
                                {t('filters.failed')} ({failedCount})
                            </Button>
                            <Button type="button" size="xs" variant={filter === 'active' ? 'secondary' : 'ghost'} onClick={() => setFilter('active')} className="rounded-lg text-xs">
                                {t('filters.active')}
                            </Button>
                        </>
                    ) : (
                        HEALTH_EVENT_SCOPES.map((item) => (
                            <Button
                                key={item}
                                type="button"
                                size="xs"
                                variant={healthScope === item ? 'secondary' : 'ghost'}
                                onClick={() => setHealthScope(item)}
                                className="rounded-lg text-xs"
                            >
                                {t(`health.scopes.${item}`)}
                            </Button>
                        ))
                    )}
                </div>

                <div className="relative w-full sm:ml-auto sm:w-60 lg:w-80 sm:shrink-0">
                    <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" />
                    <Input
                        value={searchValue}
                        onChange={(event) => {
                            if (view === 'requests') {
                                setRequestSearch(event.target.value);
                            } else {
                                setHealthSearch(event.target.value);
                            }
                        }}
                        placeholder={searchPlaceholder}
                        aria-label={searchPlaceholder}
                        className="h-8 rounded-xl pl-8 text-xs md:text-xs"
                    />
                </div>
            </div>

            {view === 'health' ? (
                <div className="min-h-0 flex-1">
                    <HealthEventsPanel
                        events={filteredHealthEvents}
                        totalCount={healthEventsData?.length ?? 0}
                        hasSearch={Boolean(healthSearch.trim())}
                        isLoading={healthLoading}
                        error={healthError}
                        onRetry={() => void refetchHealthEvents()}
                    />
                </div>
            ) : isLoading ? (
                <div className="flex flex-1 items-center justify-center">
                    <Loader2 className="size-6 animate-spin text-muted-foreground" />
                </div>
            ) : filteredLogs.length === 0 ? (
                <div className="flex flex-1 flex-col items-center justify-center gap-3 text-muted-foreground">
                    {!error && <Logs className="size-8" />}
                    <span className="text-sm">{error ? t('list.disconnected') : logs.length > 0 ? t('list.noMatches') : t('list.empty')}</span>
                </div>
            ) : (
                <>
                    {error && (
                        <div className="flex shrink-0 items-center justify-center px-1 pb-1 text-xs text-destructive-text">
                            <span>{t('list.disconnected')}</span>
                        </div>
                    )}
                    <div className="min-h-0 flex-1">
                        <VirtualizedGrid
                            items={filteredLogs}
                            layout="list"
                            columns={{ default: 1 }}
                            estimateItemHeight={108}
                            overscan={8}
                            getItemKey={(log) => log.request_id}
                            renderItem={(log) => <LogCard log={log} />}
                        />
                    </div>
                </>
            )}
        </div>
    );
}
