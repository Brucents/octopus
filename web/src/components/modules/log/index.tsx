import { useMemo, useState } from 'react';
import { Activity, Loader2, Logs, Search } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { useLogs } from '@/api/log';
import { VirtualizedGrid } from '@/components/common/VirtualizedGrid';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { LogCard } from './Item';
import { HealthEventsPanel } from './HealthEventsPanel';

type LogFilter = 'all' | 'retried' | 'failed' | 'active';

// Log 展示进程内请求概览流及持久化的熔断/健康事件历史。
export function Log() {
    const t = useTranslations('log');
    const [view, setView] = useState<'requests' | 'health'>('requests');
    const [filter, setFilter] = useState<LogFilter>('all');
    const [search, setSearch] = useState('');
    const { logs, isLoading, error } = useLogs();

    const filteredLogs = useMemo(() => {
        const q = search.trim().toLowerCase();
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
                || (log.error ?? '').toLowerCase().includes(q)
                || (log.last_attempt_error ?? '').toLowerCase().includes(q);
        });
    }, [logs, filter, search]);

    const retriedCount = useMemo(() => logs.filter((item) => item.failed_attempt_count > 0).length, [logs]);
    const failedCount = useMemo(() => logs.filter((item) => item.status === 'failed' || item.status === 'canceled').length, [logs]);

    return (
        <div className="flex h-full min-h-0 flex-col gap-3">
            <div className="flex flex-wrap items-center gap-2 shrink-0">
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

                {view === 'requests' && (
                    <>
                        <div className="flex max-w-full flex-wrap items-center gap-1 rounded-xl border border-border bg-card p-1">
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
                        </div>
                        <div className="relative w-full sm:ml-auto sm:w-auto sm:min-w-44 sm:max-w-xs sm:flex-1">
                            <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" />
                            <Input
                                value={search}
                                onChange={(event) => setSearch(event.target.value)}
                                placeholder={t('list.searchPlaceholder')}
                                className="h-8 rounded-xl pl-8 text-xs"
                            />
                        </div>
                    </>
                )}
            </div>

            {view === 'health' ? (
                <div className="min-h-0 flex-1">
                    <HealthEventsPanel />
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
