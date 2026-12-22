import { useMemo, useState } from 'react';
import { useTranslations } from 'use-intl';
import { Monitor, Globe, Clock, Shield, Filter, HelpCircle, X, RefreshCw } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
import { useSettingList, useSetSetting, SettingKey } from '@/api/setting';
import { toast } from 'sonner';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';

type SystemTextKey =
    | typeof SettingKey.ProxyURL
    | typeof SettingKey.StatsSaveInterval
    | typeof SettingKey.ModelRefreshInterval
    | typeof SettingKey.CORSAllowOrigins
    | typeof SettingKey.ModelFilter;

export function SettingSystem() {
    const t = useTranslations('setting');
    const tCommon = useTranslations('common');
    const { data: settings } = useSettingList();
    const setSetting = useSetSetting();

    // 仅记录本地未提交或失败的草稿；未编辑字段直接跟随服务端最新值，避免 30s 轮询覆盖正在输入的内容。
    const [drafts, setDrafts] = useState<Partial<Record<SystemTextKey, string>>>({});
    const [confirmedValues, setConfirmedValues] = useState<Partial<Record<SystemTextKey, string>>>({});
    const [savingKeys, setSavingKeys] = useState<Set<SystemTextKey>>(new Set());
    const [corsInputValue, setCorsInputValue] = useState('');

    const serverValues = useMemo<Record<SystemTextKey, string>>(() => {
        const map = new Map((settings ?? []).map((item) => [item.key, item.value]));
        return {
            [SettingKey.ProxyURL]: map.get(SettingKey.ProxyURL) ?? confirmedValues[SettingKey.ProxyURL] ?? '',
            [SettingKey.StatsSaveInterval]: map.get(SettingKey.StatsSaveInterval) ?? confirmedValues[SettingKey.StatsSaveInterval] ?? '',
            [SettingKey.ModelRefreshInterval]: map.get(SettingKey.ModelRefreshInterval) ?? confirmedValues[SettingKey.ModelRefreshInterval] ?? '',
            [SettingKey.CORSAllowOrigins]: map.get(SettingKey.CORSAllowOrigins) ?? confirmedValues[SettingKey.CORSAllowOrigins] ?? '',
            [SettingKey.ModelFilter]: map.get(SettingKey.ModelFilter) ?? confirmedValues[SettingKey.ModelFilter] ?? '',
        };
    }, [settings, confirmedValues]);

    const proxyUrl = drafts[SettingKey.ProxyURL] ?? serverValues[SettingKey.ProxyURL];
    const statsSaveInterval = drafts[SettingKey.StatsSaveInterval] ?? serverValues[SettingKey.StatsSaveInterval];
    const modelRefreshInterval = drafts[SettingKey.ModelRefreshInterval] ?? serverValues[SettingKey.ModelRefreshInterval];
    const corsAllowOrigins = drafts[SettingKey.CORSAllowOrigins] ?? serverValues[SettingKey.CORSAllowOrigins];
    const modelFilter = drafts[SettingKey.ModelFilter] ?? serverValues[SettingKey.ModelFilter];

    const setFieldDraft = (key: SystemTextKey, value: string) => {
        setDrafts((prev) => ({ ...prev, [key]: value }));
    };

    const handleSave = (key: SystemTextKey, value: string) => {
        if (savingKeys.has(key)) return;
        const baseline = serverValues[key];
        if (value === baseline) {
            setDrafts((prev) => {
                if (!(key in prev)) return prev;
                const next = { ...prev };
                delete next[key];
                return next;
            });
            return;
        }

        setSavingKeys((prev) => new Set(prev).add(key));
        setSetting.mutate(
            { key, value },
            {
                onSuccess: () => {
                    setConfirmedValues((prev) => ({ ...prev, [key]: value }));
                    toast.success(t('saved'));
                    setDrafts((prev) => {
                        if (prev[key] !== value) return prev;
                        const next = { ...prev };
                        delete next[key];
                        return next;
                    });
                },
                onError: (err) => {
                    toast.error(err instanceof Error ? err.message : t('saveFailed'));
                },
                onSettled: () => {
                    setSavingKeys((prev) => {
                        const next = new Set(prev);
                        next.delete(key);
                        return next;
                    });
                },
            }
        );
    };

    const corsAllowOriginsList = useMemo(() => {
        const value = corsAllowOrigins.trim();
        if (!value) return [];
        if (value === '*') return ['*'];
        return Array.from(new Set(
            value
                .split(/[,\n，]/)
                .map(item => item.trim())
                .filter(Boolean)
        ));
    }, [corsAllowOrigins]);

    const corsAllowOriginsDisplay = useMemo(
        () => (corsAllowOriginsList.length > 0 ? corsAllowOriginsList.join(', ') : t('corsAllowOrigins.hint')),
        [corsAllowOriginsList, t]
    );

    const saveCorsAllowOrigins = (origins: string[]) => {
        const normalizedOrigins = Array.from(new Set(
            origins
                .map(origin => origin.trim())
                .filter(Boolean)
        ));
        const normalizedValue = normalizedOrigins.includes('*') ? '*' : normalizedOrigins.join(',');
        setFieldDraft(SettingKey.CORSAllowOrigins, normalizedValue);
        handleSave(SettingKey.CORSAllowOrigins, normalizedValue);
    };

    const handleAddCorsOrigin = () => {
        const newOrigins = Array.from(new Set(
            corsInputValue
                .split(/[,\n，]/)
                .map(item => item.trim())
                .filter(Boolean)
        ));
        if (newOrigins.length === 0) return;

        if (newOrigins.includes('*')) {
            saveCorsAllowOrigins(['*']);
            setCorsInputValue('');
            return;
        }

        const base = corsAllowOriginsList.includes('*') ? [] : corsAllowOriginsList;
        const merged = Array.from(new Set([...base, ...newOrigins]));
        saveCorsAllowOrigins(merged);
        setCorsInputValue('');
    };

    const handleRemoveCorsOrigin = (originToRemove: string) => {
        const nextOrigins = corsAllowOriginsList.filter(origin => origin !== originToRemove);
        saveCorsAllowOrigins(nextOrigins);
    };

    return (
        <div className="@container/card rounded-3xl border border-border bg-card p-6 space-y-5">
            <h2 className="text-lg font-bold text-card-foreground flex items-center gap-2">
                <Monitor className="h-5 w-5 shrink-0" />
                {t('system')}
            </h2>

            {/* 代理地址 */}
            <div className="flex flex-col gap-2 @[360px]/card:flex-row @[360px]/card:items-center @[360px]/card:justify-between @[360px]/card:gap-4">
                <div className="flex items-center gap-3 min-w-0">
                    <Globe className="h-5 w-5 shrink-0 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('proxyUrl.label')}</span>
                </div>
                <Input
                    value={proxyUrl}
                    disabled={savingKeys.has(SettingKey.ProxyURL)}
                    onChange={(e) => setFieldDraft(SettingKey.ProxyURL, e.target.value)}
                    onBlur={() => handleSave(SettingKey.ProxyURL, proxyUrl)}
                    onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                            e.preventDefault();
                            handleSave(SettingKey.ProxyURL, proxyUrl);
                        }
                    }}
                    placeholder={t('proxyUrl.placeholder')}
                    className="w-full rounded-xl @[360px]/card:w-48 @[360px]/card:shrink-0"
                />
            </div>

            {/* 统计保存周期 */}
            <div className="flex flex-col gap-2 @[360px]/card:flex-row @[360px]/card:items-center @[360px]/card:justify-between @[360px]/card:gap-4">
                <div className="flex items-center gap-3 min-w-0">
                    <Clock className="h-5 w-5 shrink-0 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('statsSaveInterval.label')}</span>
                </div>
                <Input
                    type="number"
                    value={statsSaveInterval}
                    disabled={savingKeys.has(SettingKey.StatsSaveInterval)}
                    onChange={(e) => setFieldDraft(SettingKey.StatsSaveInterval, e.target.value)}
                    onBlur={() => handleSave(SettingKey.StatsSaveInterval, statsSaveInterval)}
                    onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                            e.preventDefault();
                            handleSave(SettingKey.StatsSaveInterval, statsSaveInterval);
                        }
                    }}
                    placeholder={t('statsSaveInterval.placeholder')}
                    className="w-full rounded-xl @[360px]/card:w-48 @[360px]/card:shrink-0"
                />
            </div>

            {/* 模型定时刷新 */}
            <div className="flex flex-col gap-2 @[360px]/card:flex-row @[360px]/card:items-center @[360px]/card:justify-between @[360px]/card:gap-4">
                <div className="flex items-center gap-3 min-w-0">
                    <RefreshCw className="h-5 w-5 shrink-0 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('modelRefreshInterval.label')}</span>
                    <Tooltip>
                        <TooltipTrigger asChild>
                            <button
                                type="button"
                                aria-label={t('modelRefreshInterval.hint')}
                                className="inline-flex shrink-0 cursor-help items-center justify-center rounded-sm text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                            >
                                <HelpCircle className="size-4" />
                            </button>
                        </TooltipTrigger>
                        <TooltipContent side="top" sideOffset={8} align="center" className="max-w-64 break-words">
                            {t('modelRefreshInterval.hint')}
                        </TooltipContent>
                    </Tooltip>
                </div>
                <Input
                    type="number"
                    min={0}
                    value={modelRefreshInterval}
                    disabled={savingKeys.has(SettingKey.ModelRefreshInterval)}
                    onChange={(e) => setFieldDraft(SettingKey.ModelRefreshInterval, e.target.value)}
                    onBlur={() => handleSave(SettingKey.ModelRefreshInterval, modelRefreshInterval)}
                    onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                            e.preventDefault();
                            handleSave(SettingKey.ModelRefreshInterval, modelRefreshInterval);
                        }
                    }}
                    placeholder={t('modelRefreshInterval.placeholder')}
                    className="w-full rounded-xl @[360px]/card:w-48 @[360px]/card:shrink-0"
                />
            </div>

            {/* 全局模型过滤 */}
            <div className="flex flex-col gap-2 @[360px]/card:flex-row @[360px]/card:items-center @[360px]/card:justify-between @[360px]/card:gap-4">
                <div className="flex items-center gap-3 min-w-0">
                    <Filter className="h-5 w-5 shrink-0 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('modelFilter.label')}</span>
                    <Tooltip>
                        <TooltipTrigger asChild>
                            <button
                                type="button"
                                aria-label={t('modelFilter.hint')}
                                className="inline-flex shrink-0 cursor-help items-center justify-center rounded-sm text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                            >
                                <HelpCircle className="size-4" />
                            </button>
                        </TooltipTrigger>
                        <TooltipContent side="top" sideOffset={8} align="center" className="max-w-64 break-words">
                            {t('modelFilter.hint')}
                        </TooltipContent>
                    </Tooltip>
                </div>
                <Input
                    value={modelFilter}
                    disabled={savingKeys.has(SettingKey.ModelFilter)}
                    onChange={(e) => setFieldDraft(SettingKey.ModelFilter, e.target.value)}
                    onBlur={() => handleSave(SettingKey.ModelFilter, modelFilter)}
                    onKeyDown={(e) => {
                        if (e.key === 'Enter') {
                            e.preventDefault();
                            handleSave(SettingKey.ModelFilter, modelFilter);
                        }
                    }}
                    placeholder={t('modelFilter.placeholder')}
                    className="w-full rounded-xl @[360px]/card:w-48 @[360px]/card:shrink-0"
                />
            </div>

            {/* CORS 跨域白名单 */}
            <div className="flex flex-col gap-2 @[360px]/card:flex-row @[360px]/card:items-center @[360px]/card:justify-between @[360px]/card:gap-4">
                <div className="flex items-center gap-3 min-w-0">
                    <Shield className="h-5 w-5 shrink-0 text-muted-foreground" />
                    <span className="text-sm font-medium">{t('corsAllowOrigins.label')}</span>
                    <Tooltip>
                        <TooltipTrigger asChild>
                            <button
                                type="button"
                                aria-label={`${t('corsAllowOrigins.hint')} ${t('corsAllowOrigins.example')}`}
                                className="inline-flex shrink-0 cursor-help items-center justify-center rounded-sm text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                            >
                                <HelpCircle className="size-4" />
                            </button>
                        </TooltipTrigger>
                        <TooltipContent side="top" sideOffset={8} align="center" className="max-w-64 break-words">
                            {t('corsAllowOrigins.hint')}
                            <br />
                            {t('corsAllowOrigins.example')}
                        </TooltipContent>
                    </Tooltip>
                </div>
                <Popover>
                    <PopoverTrigger asChild>
                        <button
                            type="button"
                            className="border-input focus-visible:border-ring focus-visible:ring-ring/50 w-full min-h-9 rounded-xl border bg-transparent px-3 py-2 text-left text-sm shadow-xs transition-[color,box-shadow] outline-none focus-visible:ring-[3px] @[360px]/card:w-48 @[360px]/card:shrink-0"
                        >
                            <span className={`block overflow-hidden text-ellipsis whitespace-nowrap ${corsAllowOriginsList.length === 0 ? 'text-muted-foreground' : ''}`}>
                                {corsAllowOriginsDisplay}
                            </span>
                        </button>
                    </PopoverTrigger>
                    <PopoverContent className="w-72 space-y-2 rounded-3xl p-3 bg-card">
                        <div className="flex items-center gap-1.5">
                            <Input
                                value={corsInputValue}
                                disabled={savingKeys.has(SettingKey.CORSAllowOrigins)}
                                onChange={(e) => setCorsInputValue(e.target.value)}
                                onKeyDown={(e) => {
                                    if (e.key === 'Enter') {
                                        e.preventDefault();
                                        handleAddCorsOrigin();
                                    }
                                }}
                                placeholder="https://example.com"
                                className="h-9 flex-1 rounded-xl"
                                autoFocus
                            />
                            <Button
                                type="button"
                                size="sm"
                                variant="secondary"
                                disabled={!corsInputValue.trim() || savingKeys.has(SettingKey.CORSAllowOrigins)}
                                onClick={handleAddCorsOrigin}
                                className="h-9 shrink-0 rounded-xl px-3"
                            >
                                {tCommon('add')}
                            </Button>
                        </div>
                        <p className="px-0.5 text-[11px] leading-relaxed text-muted-foreground">
                            {t('corsAllowOrigins.example')}
                        </p>
                        <div className="max-h-48 space-y-1 overflow-y-auto">
                            {corsAllowOriginsList.length > 0 && (
                                corsAllowOriginsList.map((origin) => (
                                    <div key={origin} className="flex items-center justify-between gap-2 rounded-xl border border-border/60 px-2 py-1">
                                        <span className="break-all text-xs leading-5">{origin}</span>
                                        <button
                                            type="button"
                                            disabled={savingKeys.has(SettingKey.CORSAllowOrigins)}
                                            onClick={() => handleRemoveCorsOrigin(origin)}
                                            className="shrink-0 text-muted-foreground transition-colors hover:text-destructive-text disabled:opacity-50"
                                            aria-label={`${tCommon('close')}: ${origin}`}
                                        >
                                            <X className="size-4" />
                                        </button>
                                    </div>
                                ))
                            )}
                        </div>
                    </PopoverContent>
                </Popover>
            </div>
        </div>
    );
}
