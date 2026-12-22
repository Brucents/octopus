import { useState, type Dispatch, type SetStateAction } from 'react';
import { Check, ChevronRight, ChevronsDownUp, ChevronsUpDown, Eraser, Plus, Search, Trash2, type LucideIcon } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { Protocol } from '@/api/channel';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { IconButton } from '@/components/common/IconButton';
import { grantKey, type ChannelFormState } from './state';

type FormSetter = Dispatch<SetStateAction<ChannelFormState>>;
type KeyFilter = { mode: 'granted' | 'ungranted' | 'all'; search: string };

// 表头与模型行共用固定的三协议列与删除列; 协议位归属模型, 与凭据无关。
// 渠道声明了上游协议时协议列锁定为声明值, 不允许逐模型修改。
function GrantCells({ state, setState, models, remove, canRemove = models.length > 0, locked = false, icon: Icon, tip }: {
    state: ChannelFormState;
    setState: FormSetter;
    models: string[];
    remove?: () => void;
    canRemove?: boolean;
    locked?: boolean;
    icon: LucideIcon;
    tip: string;
}) {
    const cell = (bit: number, label: string) => {
        let on = 0;
        for (const modelName of models) {
            if ((state.modelProtocols.get(modelName) ?? 0) & bit) on++;
        }
        const total = models.length;
        const value = total === 0 || on === 0 ? false : on === total ? true : 'indeterminate';
        return (
            <span className="flex w-7 justify-center">
                <Checkbox checked={value} disabled={total === 0 || locked} aria-label={label} onCheckedChange={() => setState((prev) => {
                    const modelProtocols = new Map(prev.modelProtocols);
                    const currentModels = new Set(prev.models);
                    for (const modelName of models) {
                        if (!currentModels.has(modelName)) continue;
                        const current = modelProtocols.get(modelName) ?? 0;
                        const protocols = value === true ? current & ~bit : current | bit;
                        // 模型至少要保留一个协议位, 否则无法转发; 需先勾选新协议再取消旧协议。
                        if (protocols !== 0) modelProtocols.set(modelName, protocols);
                    }
                    return { ...prev, modelProtocols };
                })} />
            </span>
        );
    };
    return (
        <>
            {cell(Protocol.OpenAIChatCompletion, 'OpenAI Chat')}
            {cell(Protocol.OpenAIResponse, 'OpenAI Responses')}
            {cell(Protocol.AnthropicMessage, 'Anthropic Messages')}
            <span className="flex w-7 justify-center">
                {remove && <IconButton onClick={remove} disabled={!canRemove} className="size-7 hover:text-destructive-text" tip={tip} aria-label={tip}><Icon className="size-3.5" /></IconButton>}
            </span>
        </>
    );
}

export function FormGrants({ state, setState }: { state: ChannelFormState; setState: FormSetter }) {
    const t = useTranslations('channel.form');
    const [expanded, setExpanded] = useState(new Set<string>());
    const [adding, setAdding] = useState('');
    const [search, setSearch] = useState('');
    const [keyFilters, setKeyFilters] = useState<Record<string, KeyFilter>>({});
    const [keySearchOpen, setKeySearchOpen] = useState(new Set<string>());
    const keyNames = state.keys.map((key) => key.name);
    const term = search.trim().toLowerCase();
    const visibleModels = state.models.filter((model) => model.toLowerCase().includes(term));
    const allExpanded = visibleModels.length > 0 && visibleModels.every((model) => expanded.has(model));
    const grantedCount = (model: string) => keyNames.filter((key) => state.grants.has(grantKey(model, key))).length;

    const removeModel = (modelName: string) => setState((prev) => {
        const modelProtocols = new Map(prev.modelProtocols);
        modelProtocols.delete(modelName);
        return {
            ...prev,
            models: prev.models.filter((model) => model !== modelName),
            modelProtocols,
            grants: new Set([...prev.grants].filter((mapKey) => mapKey.split('\0')[0] !== modelName)),
        };
    });

    // 新模型默认 Responses 协议, 并授权给所有启用凭据; 全禁用时仍可预先配置授权。
    const addModel = () => {
        const name = adding.trim();
        if (!name || state.models.includes(name)) return;
        setState((prev) => {
            if (prev.models.includes(name)) return prev;
            const enabledKeys = prev.keys.filter((key) => key.enabled);
            const targets = enabledKeys.length ? enabledKeys : prev.keys;
            const modelProtocols = new Map(prev.modelProtocols);
            modelProtocols.set(name, prev.protocols !== 0 ? prev.protocols : Protocol.OpenAIResponse);
            const grants = new Set(prev.grants);
            for (const key of targets) grants.add(grantKey(name, key.name));
            return { ...prev, models: [...prev.models, name], modelProtocols, grants };
        });
        setAdding('');
    };

    const toggleModels = (models: string[], open: boolean) => {
        setExpanded((prev) => {
            const next = new Set(prev);
            for (const model of models) { if (open) next.add(model); else next.delete(model); }
            return next;
        });
        if (open) setKeyFilters((prev) => {
            const next = { ...prev };
            for (const model of models) next[model] = { mode: grantedCount(model) > 0 ? 'granted' : 'all', search: '' };
            return next;
        });
    };

    if (state.keys.length === 0) return <p className="flex h-full items-center justify-center text-sm text-muted-foreground">{t('keysRequiredFirst')}</p>;

    return (
        <div className="flex h-full min-h-0 flex-col gap-3">
            <div className="flex shrink-0 flex-col gap-2 sm:flex-row">
                <div className="relative min-w-0 flex-1">
                    <Search className="pointer-events-none absolute left-3 top-2.5 size-3.5 text-muted-foreground" />
                    <Input value={search} onChange={(event) => setSearch(event.target.value)} placeholder={t('modelSearch')} aria-label={t('modelSearch')} className="h-9 rounded-xl pl-8 text-xs" />
                </div>
                <div className="flex h-9 min-w-0 flex-1 items-center gap-1 rounded-xl border border-input bg-background pl-3 pr-1 shadow-xs transition-[color,box-shadow] focus-within:border-ring focus-within:ring-[3px] focus-within:ring-ring/50 dark:bg-input/30">
                    <Plus className="size-3.5 shrink-0 text-muted-foreground" />
                    <input
                        value={adding}
                        onChange={(event) => setAdding(event.target.value)}
                        onKeyDown={(event) => { if (event.key === 'Enter') { event.preventDefault(); addModel(); } }}
                        placeholder={t('modelCustomPlaceholder')}
                        aria-label={t('modelCustomPlaceholder')}
                        className="h-full min-w-0 flex-1 bg-transparent px-1 text-xs outline-none placeholder:text-muted-foreground"
                    />
                    <IconButton
                        onClick={addModel}
                        disabled={!adding.trim() || state.models.includes(adding.trim())}
                        tip={t('modelAdd')}
                        aria-label={t('modelAdd')}
                        className={'size-7 shrink-0 rounded-lg ' + (adding.trim() && !state.models.includes(adding.trim()) ? 'bg-primary text-primary-foreground hover:bg-primary/90 hover:text-primary-foreground' : '')}
                    >
                        <Check className="size-4" />
                    </IconButton>
                </div>
            </div>

            <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border border-border">
                <div className="flex shrink-0 flex-col border-b border-border bg-muted/30 px-3 py-1.5">
                    <div className="flex items-center gap-1">
                        <span className="flex-1" />
                        <span title="OpenAI Chat" className="w-7 text-center text-[10px] font-medium text-muted-foreground">Chat</span>
                        <span title="OpenAI Responses" className="w-7 text-center text-[10px] font-medium text-muted-foreground">Resp</span>
                        <span title="Anthropic Messages" className="w-7 text-center text-[10px] font-medium text-muted-foreground">Msg</span>
                        <span className="w-7" />
                    </div>
                    <div className="flex items-center gap-1 pt-0.5">
                        <IconButton onClick={() => toggleModels(visibleModels, !allExpanded)} disabled={!visibleModels.length} className="size-5" tip={allExpanded ? t('grantCollapseAll') : t('grantExpandAll')} aria-label={allExpanded ? t('grantCollapseAll') : t('grantExpandAll')}>
                            {allExpanded ? <ChevronsDownUp className="size-3.5" /> : <ChevronsUpDown className="size-3.5" />}
                        </IconButton>
                        <span className="ml-auto" />
                        <GrantCells state={state} setState={setState} models={visibleModels} locked={state.protocols !== 0} remove={() => setState((prev) => ({ ...prev, models: [], modelProtocols: new Map(), grants: new Set() }))} canRemove={state.models.length > 0} icon={Eraser} tip={t('grantClearAll')} />
                    </div>
                </div>
                <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
                    {visibleModels.length === 0 ? <p className="px-3 py-6 text-center text-sm text-muted-foreground">{t(state.models.length ? 'modelNoMatches' : 'modelNoSelected')}</p> : visibleModels.map((modelName) => {
                        const isOpen = expanded.has(modelName);
                        const granted = grantedCount(modelName);
                        const filter = keyFilters[modelName] ?? { mode: granted > 0 ? 'granted' : 'all', search: '' };
                        const visibleKeys = state.keys.filter((key) => {
                            const hasGrant = state.grants.has(grantKey(modelName, key.name));
                            return (filter.mode === 'all' || (filter.mode === 'granted' ? hasGrant : !hasGrant))
                                && key.name.toLowerCase().includes(filter.search.trim().toLowerCase());
                        });
                        return (
                            <div key={modelName} className="border-b border-border last:border-0">
                                <div className="flex items-center gap-1 px-3 py-2">
                                    <button type="button" onClick={() => toggleModels([modelName], !isOpen)} aria-expanded={isOpen} className="flex min-w-0 flex-1 items-center gap-1.5 text-left">
                                        <ChevronRight className={'size-3.5 shrink-0 text-muted-foreground transition-transform ' + (isOpen ? 'rotate-90' : '')} />
                                        <span className="truncate text-sm">{modelName}</span>
                                        {(state.modelProtocols.get(modelName) ?? 0) === 0 && (
                                            <span className="shrink-0 rounded border border-destructive/30 bg-destructive/10 px-1 text-[10px] leading-4 text-destructive-text">{t('modelMissingProtocol')}</span>
                                        )}
                                        <span className="shrink-0 text-xs tabular-nums text-muted-foreground">{granted}/{keyNames.length}</span>
                                    </button>
                                    <GrantCells state={state} setState={setState} models={[modelName]} locked={state.protocols !== 0} remove={() => removeModel(modelName)} icon={Trash2} tip={t('modelRemove')} />
                                </div>
                                {isOpen && (
                                    <div className="border-t border-border/60 bg-muted/20">
                                        <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2">
                                            <div className="flex h-8 w-fit max-w-full shrink-0 items-center gap-0.5 overflow-x-auto rounded-xl bg-muted/50 p-0.5 text-[11px] tabular-nums">
                                                {(['granted', 'ungranted', 'all'] as const).map((mode) => (
                                                    <button key={mode} type="button" aria-pressed={filter.mode === mode} onClick={() => setKeyFilters((prev) => ({ ...prev, [modelName]: { ...filter, mode } }))} className={'h-7 whitespace-nowrap rounded-lg px-2.5 transition-colors ' + (filter.mode === mode ? 'bg-background font-medium text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground')}>
                                                        {t(mode === 'granted' ? 'grantFilterGranted' : mode === 'ungranted' ? 'grantFilterUngranted' : 'grantFilterAll', { count: mode === 'granted' ? granted : mode === 'ungranted' ? keyNames.length - granted : keyNames.length })}
                                                    </button>
                                                ))}
                                            </div>
                                            {keySearchOpen.has(modelName)
                                                ? (
                                                    <div className="relative min-w-36 flex-1">
                                                        <Search className="pointer-events-none absolute left-3 top-2.5 size-3.5 text-muted-foreground" />
                                                        <Input
                                                            autoFocus
                                                            value={filter.search}
                                                            onChange={(event) => setKeyFilters((prev) => ({ ...prev, [modelName]: { ...filter, search: event.target.value } }))}
                                                            onBlur={() => {
                                                                if (filter.search.trim()) return;
                                                                setKeySearchOpen((prev) => {
                                                                    const next = new Set(prev);
                                                                    next.delete(modelName);
                                                                    return next;
                                                                });
                                                            }}
                                                            onKeyDown={(event) => {
                                                                if (event.key !== 'Escape') return;
                                                                event.preventDefault();
                                                                event.stopPropagation();
                                                                setKeyFilters((prev) => ({ ...prev, [modelName]: { ...filter, search: '' } }));
                                                                setKeySearchOpen((prev) => {
                                                                    const next = new Set(prev);
                                                                    next.delete(modelName);
                                                                    return next;
                                                                });
                                                                event.currentTarget.blur();
                                                            }}
                                                            placeholder={t('grantKeySearch')}
                                                            aria-label={t('grantKeySearch')}
                                                            className="h-8 rounded-xl pl-8 text-xs"
                                                        />
                                                    </div>
                                                )
                                                : (
                                                    <div className="flex items-center justify-end">
                                                        <IconButton
                                                            onClick={() => setKeySearchOpen((prev) => new Set(prev).add(modelName))}
                                                            className="size-8 shrink-0"
                                                            tip={t('grantKeySearch')}
                                                            aria-label={t('grantKeySearch')}
                                                        >
                                                            <Search className="size-4" />
                                                        </IconButton>
                                                    </div>
                                                )}
                                        </div>
                                        {visibleKeys.length === 0
                                            ? <p className="px-4 pb-3 pt-1 text-center text-xs text-muted-foreground">{t('keyNoMatches')}</p>
                                            : (
                                                <div className="grid grid-cols-1 gap-1.5 px-4 pb-3 sm:grid-cols-2">
                                                    {visibleKeys.map((key) => {
                                                        const mapKey = grantKey(modelName, key.name);
                                                        const hasGrant = state.grants.has(mapKey);
                                                        return (
                                                            <button
                                                                key={key.name}
                                                                type="button"
                                                                role="checkbox"
                                                                aria-checked={hasGrant}
                                                                aria-label={t('grantToggle', { name: key.name })}
                                                                onClick={() => setState((prev) => {
                                                                    const grants = new Set(prev.grants);
                                                                    if (grants.has(mapKey)) grants.delete(mapKey);
                                                                    else grants.add(mapKey);
                                                                    return { ...prev, grants };
                                                                })}
                                                                className={'flex w-full items-center gap-2 rounded-lg border px-2.5 py-1.5 text-left text-xs transition-colors ' + (hasGrant ? 'border-primary/25 bg-background text-foreground shadow-xs hover:border-primary/40' : 'border-dashed border-border/70 bg-transparent text-muted-foreground hover:border-solid hover:border-border hover:bg-background/70')}
                                                            >
                                                                <span aria-hidden className={'flex size-4 shrink-0 items-center justify-center rounded-[4px] border shadow-xs transition-colors ' + (hasGrant ? 'border-primary bg-primary text-primary-foreground' : 'border-input bg-background dark:bg-input/30')}>
                                                                    {hasGrant && <Check className="size-3.5" />}
                                                                </span>
                                                                <span className="min-w-0 flex-1 truncate">{key.name}</span>
                                                            </button>
                                                        );
                                                    })}
                                                </div>
                                            )}
                                    </div>
                                )}
                            </div>
                        );
                    })}
                </div>
            </div>
        </div>
    );
}
