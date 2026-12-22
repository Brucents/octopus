import { Activity, ScrollText, Trash2 } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { useClearHealthEvents, useClearLogs } from '@/api/log';
import { Button } from '@/components/ui/button';
import { toast } from 'sonner';

// SettingLog 提供进程内已完成请求日志与持久化健康事件的独立清空操作。
export function SettingLog() {
    const t = useTranslations('setting');
    const clearLogs = useClearLogs();
    const clearHealthEvents = useClearHealthEvents();

    const handleClearLogs = () => {
        clearLogs.mutate(undefined, {
            onSuccess: () => toast.success(t('log.clearSuccess')),
            onError: () => toast.error(t('log.clearFailed')),
        });
    };

    const handleClearHealthEvents = () => {
        clearHealthEvents.mutate(undefined, {
            onSuccess: () => toast.success(t('log.clearHealthSuccess')),
            onError: () => toast.error(t('log.clearHealthFailed')),
        });
    };

    return (
        <div className="space-y-5 rounded-3xl border border-border bg-card p-6">
            <h2 className="flex items-center gap-2 text-lg font-bold text-card-foreground">
                <ScrollText className="size-5" />
                {t('log.title')}
            </h2>
            <div className="space-y-4">
                <div className="flex items-center justify-between gap-4">
                    <div className="flex items-center gap-3 min-w-0">
                        <Trash2 className="size-5 shrink-0 text-muted-foreground" />
                        <div className="min-w-0">
                            <div className="text-sm font-medium">{t('log.clear.label')}</div>
                            <p className="text-xs text-muted-foreground">{t('log.clear.hint')}</p>
                        </div>
                    </div>
                    <Button
                        variant="destructive"
                        size="sm"
                        onClick={handleClearLogs}
                        disabled={clearLogs.isPending}
                        className="shrink-0 rounded-xl"
                    >
                        {clearLogs.isPending ? t('log.clear.clearing') : t('log.clear.button')}
                    </Button>
                </div>

                <div className="flex items-center justify-between gap-4 border-t border-border pt-4">
                    <div className="flex items-center gap-3 min-w-0">
                        <Activity className="size-5 shrink-0 text-muted-foreground" />
                        <div className="min-w-0">
                            <div className="text-sm font-medium">{t('log.clearHealth.label')}</div>
                            <p className="text-xs text-muted-foreground">{t('log.clearHealth.hint')}</p>
                        </div>
                    </div>
                    <Button
                        variant="outline"
                        size="sm"
                        onClick={handleClearHealthEvents}
                        disabled={clearHealthEvents.isPending}
                        className="shrink-0 rounded-xl border-destructive/30 text-destructive-text hover:bg-destructive/10 hover:text-destructive-text dark:hover:bg-destructive/20 dark:hover:text-destructive-text"
                    >
                        {clearHealthEvents.isPending ? t('log.clearHealth.clearing') : t('log.clearHealth.button')}
                    </Button>
                </div>
            </div>
        </div>
    );
}
