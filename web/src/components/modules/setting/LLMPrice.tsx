import { useEffect, useState } from 'react';
import { useTranslations } from 'use-intl';
import { Clock, DatabaseBackup, DollarSign, RefreshCw } from 'lucide-react';
import { Input } from '@/components/ui/input';
import { Button } from '@/components/ui/button';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { useSettingList, useSetSetting, SettingKey } from '@/api/setting';
import { useRebuildModelPrice, useUpdateModelPrice, useLastUpdateTime } from '@/api/model';
import { toast } from 'sonner';

export function SettingLLMPrice() {
    const t = useTranslations('setting');
    const { data: settings } = useSettingList();
    const setSetting = useSetSetting();
    const updatePrice = useUpdateModelPrice();
    const rebuildPrice = useRebuildModelPrice();
    const { data: lastUpdateTime } = useLastUpdateTime();

    const [intervalDraft, setIntervalDraft] = useState<string | undefined>(undefined);
    const [confirmedInterval, setConfirmedInterval] = useState('');
    const [isSavingInterval, setIsSavingInterval] = useState(false);
    const [confirmRebuild, setConfirmRebuild] = useState(false);
    const [rebuildCountdown, setRebuildCountdown] = useState(0);

    const serverInterval = settings?.find((s) => s.key === SettingKey.ModelInfoUpdateInterval)?.value
        ?? confirmedInterval;
    const updateInterval = intervalDraft ?? serverInterval;

    useEffect(() => {
        if (!confirmRebuild || rebuildCountdown <= 0) return;
        const timer = window.setTimeout(() => setRebuildCountdown((seconds) => seconds - 1), 1000);
        return () => window.clearTimeout(timer);
    }, [confirmRebuild, rebuildCountdown]);

    const handleSave = (value: string) => {
        if (isSavingInterval) return;
        if (value === serverInterval) {
            setIntervalDraft(undefined);
            return;
        }

        setIsSavingInterval(true);
        setSetting.mutate(
            { key: SettingKey.ModelInfoUpdateInterval, value },
            {
                onSuccess: () => {
                    setConfirmedInterval(value);
                    toast.success(t('saved'));
                    setIntervalDraft((prev) => (prev === value ? undefined : prev));
                },
                onError: (err) => {
                    toast.error(err instanceof Error ? err.message : t('saveFailed'));
                },
                onSettled: () => {
                    setIsSavingInterval(false);
                },
            }
        );
    };

    const handleManualUpdate = () => {
        updatePrice.mutate(undefined, {
            onSuccess: () => {
                toast.success(t('llmPrice.updateSuccess'));
            },
            onError: () => {
                toast.error(t('llmPrice.updateFailed'));
            }
        });
    };

    const handleRebuild = () => {
        if (rebuildCountdown > 0) return;
        rebuildPrice.mutate(undefined, {
            onSuccess: ({ count }) => {
                setConfirmRebuild(false);
                setRebuildCountdown(0);
                toast.success(t('llmPrice.rebuild.success', { count }));
            },
            onError: () => {
                setConfirmRebuild(false);
                setRebuildCountdown(0);
                toast.error(t('llmPrice.rebuild.failed'));
            }
        });
    };

    const formatLastUpdateTime = (timeStr: string | undefined) => {
        if (!timeStr) return t('llmPrice.neverUpdated');
        const date = new Date(timeStr);
        if (date.getFullYear() === 1) return t('llmPrice.neverUpdated');
        return date.toLocaleString();
    };

    return (
        <div className="@container/card rounded-3xl border border-border bg-card p-6 space-y-5">
            <h2 className="text-lg font-bold text-card-foreground flex items-center gap-2">
                <DollarSign className="h-5 w-5 shrink-0" />
                {t('llmPrice.title')}
            </h2>

            {/* 更新间隔 */}
            <div className="flex flex-col gap-2 @[360px]/card:flex-row @[360px]/card:items-center @[360px]/card:justify-between @[360px]/card:gap-4">
                <div className="flex items-center gap-3 min-w-0">
                    <Clock className="h-5 w-5 shrink-0 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('llmPrice.updateInterval.label')}</span>
                </div>
                <Input
                    type="number"
                    value={updateInterval}
                    disabled={isSavingInterval}
                    onChange={(e) => setIntervalDraft(e.target.value)}
                    onBlur={() => handleSave(updateInterval)}
                    onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                            e.preventDefault();
                            handleSave(updateInterval);
                        }
                    }}
                    placeholder={t('llmPrice.updateInterval.placeholder')}
                    className="w-full rounded-xl @[360px]/card:w-48 @[360px]/card:shrink-0"
                />
            </div>

            {/* 手动更新 */}
            <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex min-w-0 flex-col gap-1">
                    <div className="flex items-center gap-3">
                        <RefreshCw className="h-5 w-5 shrink-0 text-muted-foreground" />
                        <span className="text-sm font-medium">{t('llmPrice.manualUpdate.label')}</span>
                    </div>
                    <span className="text-xs text-muted-foreground ml-8">
                        {t('llmPrice.lastUpdate')}: {formatLastUpdateTime(lastUpdateTime)}
                    </span>
                </div>
                <Button
                    variant="outline"
                    size="sm"
                    onClick={handleManualUpdate}
                    disabled={updatePrice.isPending}
                    className="shrink-0 rounded-xl"
                >
                    {updatePrice.isPending ? t('llmPrice.manualUpdate.updating') : t('llmPrice.manualUpdate.button')}
                </Button>
            </div>

            {/* 重建价格数据 */}
            <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0">
                    <DatabaseBackup className="h-5 w-5 shrink-0 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('llmPrice.rebuild.label')}</span>
                </div>
                {!confirmRebuild ? (
                    <Button
                        variant="outline"
                        size="sm"
                        onClick={() => {
                            setRebuildCountdown(3);
                            setConfirmRebuild(true);
                        }}
                        disabled={rebuildPrice.isPending}
                        className="rounded-xl"
                    >
                        {t('llmPrice.rebuild.button')}
                    </Button>
                ) : (
                    <div className="flex items-center gap-2">
                        <Button
                            variant="ghost"
                            size="sm"
                            onClick={() => {
                                setConfirmRebuild(false);
                                setRebuildCountdown(0);
                            }}
                            disabled={rebuildPrice.isPending}
                            className="rounded-xl"
                        >
                            {t('llmPrice.rebuild.cancel')}
                        </Button>
                        <Tooltip open>
                            <TooltipTrigger asChild>
                                <span className="inline-flex">
                                    <Button
                                        variant="destructive"
                                        size="sm"
                                        onClick={handleRebuild}
                                        disabled={rebuildCountdown > 0 || rebuildPrice.isPending}
                                        className="min-w-24 rounded-xl"
                                    >
                                        {rebuildPrice.isPending
                                            ? t('llmPrice.rebuild.rebuilding')
                                            : rebuildCountdown > 0
                                                ? `${rebuildCountdown}s`
                                                : t('llmPrice.rebuild.confirm')}
                                    </Button>
                                </span>
                            </TooltipTrigger>
                            <TooltipContent side="top" sideOffset={10} align="center" hideWhenDetached className="whitespace-pre-line text-center">
                                {t('llmPrice.rebuild.description')}
                            </TooltipContent>
                        </Tooltip>
                    </div>
                )}
            </div>
        </div>
    );
}
