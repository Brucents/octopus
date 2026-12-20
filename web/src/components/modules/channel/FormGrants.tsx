import { useState, type Dispatch, type SetStateAction } from 'react';
import { ChevronRight, ChevronsDownUp, ChevronsUpDown, Eraser, Plus, Search, Trash2, type LucideIcon } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { Protocol } from '@/api/channel';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { IconButton } from '@/components/common/IconButton';
import { grantKey, type ChannelFormState } from './state';

type FormSetter = Dispatch<SetStateAction<ChannelFormState>>;
type KeyFilter = { mode: 'granted' | 'ungranted' | 'all'; search: string };

// 表头、模型行、凭据子行共用固定的三协议列与删除列。
function GrantCells({ state, setState, models, keyNames, remove, canRemove = models.length > 0, icon: Icon, tip }: {
    state: ChannelFormState;
    setState: FormSetter;
    models: string[];
    keyNames: string[];
    remove?: () => void;
    canRemove?: boolean;
    icon: LucideIcon;
    tip: string;
}) {
    const cell = (bit: number, label: string) => {
        let on = 0;
        for (const modelName of models) {
            for (const keyName of keyNames) {
                if ((state.grants.get(grantKey(modelName, keyName)) ?? 0) & bit) on++;
            }
        }
        const total = models.length * keyNames.length;
        const value = total === 0 || on === 0 ? false : on === total ? true : 'indeterminate';
        return (
            <span className="flex w-7 justify-center">
                <Checkbox checked={value} disabled={total === 0} aria-label={label} onCheckedChange={() => setState((prev) => {
                    const grants = new Map(prev.grants);
                    const currentModels = new Set(prev.models);
                    const currentKeys = new Set(prev.keys.map((key) => key.name));
                    for (const modelName of models) {
                        if (!currentModels.has(modelName)) continue;
                        for (const keyName of keyNames) {
                            if (!currentKeys.has(keyName)) continue;
                            const mapKey = grantKey(modelName, keyName);
                            const current = grants.get(mapKey) ?? 0;
                            const protocols = value === true ? current & ~bit : current | bit;
                            if (protocols === 0) grants.delete(mapKey);
                            else grants.set(mapKey, protocols);
                        }
                    }
                    return { ...prev, grants };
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
                {remove && <IconButton onClick={remove} disabled={!canRemove} className="size-7 hover:text-destructive" tip={tip} aria-label={tip}><Icon className="size-3.5" /></IconButton>}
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
    const keyNames = state.keys.map((key) => key.name);
    const term = search.trim().toLowerCase();
    const visibleModels = state.models.filter((model) => model.toLowerCase().includes(term));
    const allExpanded = visibleModels.length > 0 && visibleModels.every((model) => expanded.has(model));
    const grantedCount = (model: string) => keyNames.filter((key) => (state.grants.get(grantKey(model, key)) ?? 0) !== 0).length;

    const removeGrant = (modelName: string, keyName: string) => setState((prev) => {
        const grants = new Map(prev.grants);
        grants.delete(grantKey(modelName, keyName));
        return { ...prev, grants };
    });
    const removeModel = (modelName: string) => setState((prev) => ({
        ...prev,
        models: prev.models.filter((model) => model !== modelName),
        grants: new Map([...prev.grants].filter(([mapKey]) => mapKey.split('\0')[0] !== modelName)),
    }));

    // 每个启用凭据沿用自身已有协议并集；全禁用时仍可预先配置授权。
    const addModel = () => {
        const name = adding.trim();
        if (!name || state.models.includes(name)) return;
        setState((prev) => {
            if (prev.models.includes(name)) return prev;
            const enabledKeys = prev.keys.filter((key) => key.enabled);
            const targets = enabledKeys.length ? enabledKeys : prev.keys;
            const grants = new Map(prev.grants);
            for (const key of targets) {
                let protocols = 0;
                for (const model of prev.models) protocols |= prev.grants.get(grantKey(model, key.name)) ?? 0;
                grants.set(grantKey(name, key.name), protocols || Protocol.OpenAIResponse);
            }
            return { ...prev, models: [...prev.models, name], grants };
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
                <div className="flex min-w-0 flex-1 items-center gap-1">
                    <Input value={adding} onChange={(event) => setAdding(event.target.value)} onKeyDown={(event) => { if (event.key === 'Enter') { event.preventDefault(); addModel(); } }} placeholder={t('modelCustomPlaceholder')} aria-label={t('modelCustomPlaceholder')} className="h-9 min-w-0 flex-1 rounded-xl text-xs" />
                    <IconButton onClick={addModel} disabled={!adding.trim() || state.models.includes(adding.trim())} className="size-9 shrink-0" tip={t('modelAdd')} aria-label={t('modelAdd')}><Plus className="size-4" /></IconButton>
                </div>
            </div>

            <div className="flex min-h-0 flex-1 flex-col overflow-hidden rounded-xl border border-border">
                <div className="flex shrink-0 items-center gap-1 border-b border-border bg-muted/30 px-3 py-2">
                    <IconButton onClick={() => toggleModels(visibleModels, !allExpanded)} disabled={!visibleModels.length} className="size-5" tip={allExpanded ? t('grantCollapseAll') : t('grantExpandAll')} aria-label={allExpanded ? t('grantCollapseAll') : t('grantExpandAll')}>
                        {allExpanded ? <ChevronsDownUp className="size-3.5" /> : <ChevronsUpDown className="size-3.5" />}
                    </IconButton>
                    <span className="ml-auto min-w-0 truncate text-xs text-muted-foreground">chat / response / message</span>
                    <GrantCells state={state} setState={setState} models={visibleModels} keyNames={keyNames} remove={() => setState((prev) => ({ ...prev, models: [], grants: new Map() }))} canRemove={state.models.length > 0} icon={Eraser} tip={t('grantClearAll')} />
                </div>
                <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
                    {visibleModels.length === 0 ? <p className="px-3 py-6 text-center text-sm text-muted-foreground">{t(state.models.length ? 'modelNoMatches' : 'modelNoSelected')}</p> : visibleModels.map((modelName) => {
                        const isOpen = expanded.has(modelName);
                        const granted = grantedCount(modelName);
                        const filter = keyFilters[modelName] ?? { mode: granted > 0 ? 'granted' : 'all', search: '' };
                        const visibleKeys = state.keys.filter((key) => {
                            const hasGrant = (state.grants.get(grantKey(modelName, key.name)) ?? 0) !== 0;
                            return (filter.mode === 'all' || (filter.mode === 'granted' ? hasGrant : !hasGrant))
                                && key.name.toLowerCase().includes(filter.search.trim().toLowerCase());
                        });
                        return (
                            <div key={modelName} className="border-b border-border last:border-0">
                                <div className="flex items-center gap-1 px-3 py-2">
                                    <button type="button" onClick={() => toggleModels([modelName], !isOpen)} aria-expanded={isOpen} className="flex min-w-0 flex-1 items-center gap-1.5 text-left">
                                        <ChevronRight className={'size-3.5 shrink-0 text-muted-foreground transition-transform ' + (isOpen ? 'rotate-90' : '')} />
                                        <span className="truncate text-sm">{modelName}</span>
                                        <span className="shrink-0 text-xs tabular-nums text-muted-foreground">{granted}/{keyNames.length}</span>
                                    </button>
                                    <GrantCells state={state} setState={setState} models={[modelName]} keyNames={keyNames} remove={() => removeModel(modelName)} icon={Trash2} tip={t('modelRemove')} />
                                </div>
                                {isOpen && (
                                    <>
                                        <div className="flex flex-wrap items-center gap-2 bg-muted/20 py-1.5 pl-9 pr-3">
                                            <div className="flex shrink-0 items-center gap-2 text-[11px] tabular-nums">
                                                {(['granted', 'ungranted', 'all'] as const).map((mode) => (
                                                    <button key={mode} type="button" aria-pressed={filter.mode === mode} onClick={() => setKeyFilters((prev) => ({ ...prev, [modelName]: { ...filter, mode } }))} className={filter.mode === mode ? 'font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}>
                                                        {t(mode === 'granted' ? 'grantFilterGranted' : mode === 'ungranted' ? 'grantFilterUngranted' : 'grantFilterAll', { count: mode === 'granted' ? granted : mode === 'ungranted' ? keyNames.length - granted : keyNames.length })}
                                                    </button>
                                                ))}
                                            </div>
                                            <Input value={filter.search} onChange={(event) => setKeyFilters((prev) => ({ ...prev, [modelName]: { ...filter, search: event.target.value } }))} placeholder={t('grantKeySearch')} aria-label={t('grantKeySearch')} className="h-7 min-w-24 flex-1 rounded-lg text-xs" />
                                        </div>
                                        {visibleKeys.length === 0 && <p className="bg-muted/20 py-3 pl-9 text-xs text-muted-foreground">{t('keyNoMatches')}</p>}
                                        {visibleKeys.map((key) => {
                                            const protocols = state.grants.get(grantKey(modelName, key.name)) ?? 0;
                                            return (
                                                <div key={key.name} className={'flex items-center gap-1 bg-muted/20 py-1.5 pl-9 pr-3 ' + (protocols === 0 ? 'text-muted-foreground/60' : 'text-muted-foreground')}>
                                                    <span className="min-w-0 flex-1 truncate text-xs">{key.name}</span>
                                                    <GrantCells state={state} setState={setState} models={[modelName]} keyNames={[key.name]} remove={protocols ? () => removeGrant(modelName, key.name) : undefined} icon={Trash2} tip={t('grantRemove')} />
                                                </div>
                                            );
                                        })}
                                    </>
                                )}
                            </div>
                        );
                    })}
                </div>
            </div>
        </div>
    );
}
