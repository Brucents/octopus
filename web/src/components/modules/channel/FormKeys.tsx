import { useId, useState, type Dispatch, type SetStateAction } from 'react';
import { Plus, Trash2, Pencil, Check, RefreshCw, Search, X, ChevronDown, Square, Upload } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { Switch } from '@/components/ui/switch';
import { Progress } from '@/components/ui/progress';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
import { Tooltip, TooltipTrigger, TooltipContent } from '@/components/ui/tooltip';
import { useMorphingDialog } from '@/components/ui/morphing-dialog';
import { IconButton } from '@/components/common/IconButton';
import { useModelProbe } from './probe';
import { grantKey, type ChannelFormState } from './state';

function maskKey(key: string) {
    return key ? key.slice(0, Math.min(3, Math.floor(key.length / 3))) + '••••' + (key.length > 8 ? key.slice(-4) : '') : '';
}

export function FormKeys({ state, setState }: {
    state: ChannelFormState;
    setState: Dispatch<SetStateAction<ChannelFormState>>;
}) {
    const t = useTranslations('channel.form');
    const importId = useId();
    const { isOpen } = useMorphingDialog();
    const { probe, startBatch, stopBatch, probeMap, batchProgress, renameProbeKey, removeProbeKeys, clearBatchProgress } = useModelProbe(isOpen);
    const [editing, setEditing] = useState<string | null>(null);
    const [draft, setDraft] = useState({ name: '', key: '' });
    const [search, setSearch] = useState('');
    const [selected, setSelected] = useState(new Set<string>());
    const [importing, setImporting] = useState(false);
    const [importText, setImportText] = useState('');
    const [imported, setImported] = useState<string[]>([]);
    const [probeMenuOpen, setProbeMenuOpen] = useState(false);

    const grantCounts = new Map(state.keys.map((key) => [key.name, 0]));
    for (const [mapKey, protocols] of state.grants) {
        const keyName = mapKey.split('\0')[1];
        if (protocols && grantCounts.has(keyName)) grantCounts.set(keyName, (grantCounts.get(keyName) ?? 0) + 1);
    }
    const enabledNames = state.keys.filter((key) => key.enabled && key.key.trim()).map((key) => key.name);
    const pendingNames = enabledNames.filter((name) => probeMap[name]?.status === 'failed'
        || (probeMap[name]?.status !== 'ok' && !grantCounts.get(name)));
    const failedNames = state.keys.filter((key) => probeMap[key.name]?.status === 'failed' && key.key.trim()).map((key) => key.name);
    const importedNames = imported.filter((name) => state.keys.some((key) => key.name === name));
    const probing = batchProgress.running || Object.values(probeMap).some((value) => value.status === 'probing');
    const canProbe = !!state.base_url.trim() && enabledNames.length > 0 && !probing;
    const term = state.keys.length > 5 ? search.toLowerCase().trim() : '';
    const visibleKeys = state.keys.filter((key) => !term || key.name.toLowerCase().includes(term) || maskKey(key.key).toLowerCase().includes(term));
    const selectedNames = state.keys.filter((key) => selected.has(key.name)).map((key) => key.name);
    const selectedVisible = visibleKeys.filter((key) => selected.has(key.name)).length;
    const allSelected = visibleKeys.length > 0 && selectedVisible === visibleKeys.length;

    const lines = importText.split(/\r?\n/).map((line) => line.trim()).filter(Boolean);
    const existingValues = new Set(state.keys.map((key) => key.key.trim()));
    const importValues = [...new Set(lines)].filter((value) => !existingValues.has(value));

    const commit = (previous: string) => {
        const name = draft.name.trim();
        const keyValue = draft.key.trim();
        const original = state.keys.find((key) => key.name === previous);
        if (!original || !name || state.keys.some((key) => key.name !== previous && key.name === name)) return;
        if (original.key !== keyValue) removeProbeKeys([previous]);
        if (name !== previous) renameProbeKey(previous, name);
        setState((prev) => {
            if (!prev.keys.some((key) => key.name === previous) || prev.keys.some((key) => key.name !== previous && key.name === name)) return prev;
            const grants = new Map(prev.grants);
            if (name !== previous) {
                for (const model of prev.models) {
                    const oldKey = grantKey(model, previous);
                    const protocols = grants.get(oldKey);
                    if (protocols === undefined) continue;
                    grants.delete(oldKey);
                    grants.set(grantKey(model, name), protocols);
                }
            }
            return { ...prev, keys: prev.keys.map((key) => key.name === previous ? { ...key, name, key: keyValue } : key), grants };
        });
        setSelected((prev) => {
            const next = new Set(prev);
            if (next.delete(previous)) next.add(name);
            return next;
        });
        setImported((prev) => prev.map((value) => value === previous ? name : value));
        setEditing(null);
    };

    const remove = (names: string[]) => {
        const removed = new Set(names);
        removeProbeKeys(names);
        setState((prev) => ({
            ...prev,
            keys: prev.keys.filter((key) => !removed.has(key.name)),
            grants: new Map([...prev.grants].filter(([mapKey]) => !removed.has(mapKey.split('\0')[1]))),
        }));
        setSelected((prev) => new Set([...prev].filter((name) => !removed.has(name))));
        setImported((prev) => prev.filter((name) => !removed.has(name)));
        if (editing && removed.has(editing)) setEditing(null);
    };

    const setEnabled = (names: string[], enabled: boolean) => {
        const targets = new Set(names);
        setState((prev) => ({ ...prev, keys: prev.keys.map((key) => targets.has(key.name) ? { ...key, enabled } : key) }));
    };

    const add = () => {
        let n = state.keys.length + 1;
        while (state.keys.some((key) => key.name === 'key-' + n)) n++;
        const name = 'key-' + n;
        setState((prev) => ({ ...prev, keys: [...prev.keys, { id: 0, name, key: '', enabled: true }] }));
        setDraft({ name, key: '' });
        setSearch('');
        setEditing(name);
        setImporting(false);
    };

    const importKeys = () => {
        const names = new Set(state.keys.map((key) => key.name));
        let n = state.keys.length + 1;
        const added = importValues.map((key) => {
            while (names.has('key-' + n)) n++;
            const name = 'key-' + n++;
            names.add(name);
            return { id: 0, name, key, enabled: true };
        });
        setState((prev) => ({ ...prev, keys: [...prev.keys, ...added] }));
        setImported(added.map((key) => key.name));
        setImportText('');
        setSearch('');
        setImporting(false);
    };

    const batch = (names: string[]) => {
        setProbeMenuOpen(false);
        void startBatch(state, setState, names);
    };

    return (
        <div className="flex h-full min-h-0 flex-col gap-2">
            <div className="flex shrink-0 flex-wrap items-center justify-between gap-1">
                <span className="text-sm font-medium tabular-nums">{t('keys')} ({state.keys.length})</span>
                <div className="flex items-center gap-1">
                    {batchProgress.running ? (
                        <Button type="button" variant="secondary" onClick={stopBatch} className="h-8 rounded-xl px-2 text-xs">
                            <Square className="size-3" />{t('batchProbeStop')}
                        </Button>
                    ) : (
                        <div className="flex items-center">
                            <Button type="button" variant="secondary" disabled={!canProbe} onClick={() => batch(pendingNames.length ? pendingNames : enabledNames)} className="h-8 rounded-l-xl rounded-r-none px-2 text-xs">
                                <RefreshCw className="size-3.5" />{t('batchProbe')}
                            </Button>
                            <Popover open={probeMenuOpen} onOpenChange={setProbeMenuOpen}>
                                <PopoverTrigger asChild>
                                    <Button type="button" variant="secondary" disabled={!canProbe} aria-label={t('batchProbeOptions')} className="h-8 rounded-l-none rounded-r-xl border-l border-border px-1">
                                        <ChevronDown className="size-3.5" />
                                    </Button>
                                </PopoverTrigger>
                                <PopoverContent align="end" className="w-auto max-w-72 rounded-xl p-1">
                                    <Button type="button" variant="ghost" disabled={!pendingNames.length} onClick={() => batch(pendingNames)} className="flex h-8 w-full justify-start rounded-lg text-xs">{t('batchProbePending')}</Button>
                                    <Button type="button" variant="ghost" onClick={() => batch(enabledNames)} className="flex h-8 w-full justify-start rounded-lg text-xs">{t('batchProbeAll')}</Button>
                                </PopoverContent>
                            </Popover>
                        </div>
                    )}
                    <Button type="button" variant="outline" onClick={() => { setImporting(!importing); setEditing(null); }} className="h-8 rounded-xl px-2 text-xs" aria-pressed={importing}>
                        <Upload className="size-3.5" />{t('batchImport')}
                    </Button>
                    <IconButton onClick={add} className="size-8" tip={t('keyAdd')} aria-label={t('keyAdd')}><Plus className="size-4" /></IconButton>
                </div>
            </div>

            {importing ? (
                <div className="flex min-h-0 flex-1 flex-col gap-3 rounded-xl border border-border p-3">
                    <label htmlFor={importId} className="text-xs text-muted-foreground">{t('batchImportHint')}</label>
                    <textarea id={importId} value={importText} onChange={(event) => setImportText(event.target.value)} spellCheck={false} autoComplete="off" className="min-h-0 flex-1 resize-none rounded-xl border border-border bg-background px-3 py-2 font-mono text-xs focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring" />
                    <div className="flex shrink-0 flex-wrap items-center justify-between gap-2">
                        <span className="text-xs tabular-nums text-muted-foreground">{t('batchImportCounts', { total: lines.length, added: importValues.length, duplicates: lines.length - importValues.length })}</span>
                        <div className="flex gap-2">
                            <Button type="button" variant="secondary" onClick={() => { setImporting(false); setImportText(''); }} className="h-8 rounded-xl px-3 text-xs">{t('cancel')}</Button>
                            <Button type="button" disabled={!importValues.length} onClick={importKeys} className="h-8 rounded-xl px-3 text-xs">{t('batchImportSubmit', { count: importValues.length })}</Button>
                        </div>
                    </div>
                </div>
            ) : (
                <>
                    {importedNames.length > 0 && (
                        <div className="flex shrink-0 flex-wrap items-center gap-2 rounded-xl border border-border bg-muted/30 px-3 py-1 text-xs">
                            <span className="mr-auto tabular-nums">{t('batchImported', { count: importedNames.length })}</span>
                            <Button type="button" variant="ghost" onClick={() => batch(importedNames)} disabled={probing || !state.base_url.trim()} className="h-7 rounded-lg px-2 text-xs">{t('batchProbeNow')}</Button>
                            <IconButton onClick={() => setImported([])} className="size-6" tip={t('dismiss')} aria-label={t('dismiss')}><X className="size-3.5" /></IconButton>
                        </div>
                    )}
                    {(batchProgress.running || batchProgress.failed > 0) && (
                        <div role="status" aria-live="polite" className="flex shrink-0 flex-wrap items-center gap-2 rounded-xl border border-border bg-muted/30 px-3 py-1 text-xs">
                            <Progress value={batchProgress.total ? (batchProgress.completed / batchProgress.total) * 100 : 0} aria-label={t('batchProbe')} className="h-1 w-12 shrink-0" />
                            <span className="mr-auto tabular-nums text-muted-foreground">{t('batchProbeProgress', { completed: batchProgress.completed, total: batchProgress.total, succeeded: batchProgress.succeeded, failed: batchProgress.failed })}</span>
                            {batchProgress.running ? (
                                <Button type="button" variant="ghost" onClick={stopBatch} className="h-7 rounded-lg px-2 text-xs">{t('batchProbeStop')}</Button>
                            ) : (
                                <>
                                    <Button type="button" variant="ghost" disabled={probing || !failedNames.length || !state.base_url.trim()} onClick={() => batch(failedNames)} className="h-7 rounded-lg px-2 text-xs">{t('batchProbeRetry', { count: failedNames.length })}</Button>
                                    <IconButton onClick={clearBatchProgress} className="size-6" tip={t('dismiss')} aria-label={t('dismiss')}><X className="size-3.5" /></IconButton>
                                </>
                            )}
                        </div>
                    )}
                    {state.keys.length > 5 && (
                        <div className="relative shrink-0">
                            <Search className="pointer-events-none absolute left-3 top-2.5 size-3.5 text-muted-foreground" />
                            <Input value={search} onChange={(event) => setSearch(event.target.value)} placeholder={t('keySearch')} aria-label={t('keySearch')} className="h-8 rounded-xl pl-8 text-xs" />
                        </div>
                    )}
                    {state.keys.length > 0 && (
                        <div className="flex min-h-7 shrink-0 flex-wrap items-center gap-2 px-3 text-xs text-muted-foreground">
                            <Checkbox checked={allSelected || (selectedVisible > 0 ? 'indeterminate' : false)} disabled={!visibleKeys.length} aria-label={t('keySelectVisible')} onCheckedChange={() => setSelected((prev) => {
                                const next = new Set(prev);
                                for (const key of visibleKeys) { if (allSelected) next.delete(key.name); else next.add(key.name); }
                                return next;
                            })} />
                            {selectedNames.length > 0 ? (
                                <>
                                    <span className="tabular-nums">{t('keySelected', { count: selectedNames.length })}</span>
                                    <Button type="button" variant="ghost" onClick={() => setEnabled(selectedNames, true)} className="h-6 rounded-lg px-2 text-xs">{t('enabled')}</Button>
                                    <Button type="button" variant="ghost" onClick={() => setEnabled(selectedNames, false)} className="h-6 rounded-lg px-2 text-xs">{t('keyDisable')}</Button>
                                    <Button type="button" variant="ghost" onClick={() => remove(selectedNames)} className="h-6 rounded-lg px-2 text-xs text-destructive">{t('delete')}</Button>
                                </>
                            ) : <span>{t('keySelectVisible')}</span>}
                        </div>
                    )}
                    <div className="min-h-0 flex-1 space-y-2 overflow-y-auto overscroll-contain">
                        {visibleKeys.length === 0 && <p className="py-6 text-center text-xs text-muted-foreground">{t(state.keys.length ? 'keyNoMatches' : 'keysRequiredFirst')}</p>}
                        {visibleKeys.map((channelKey) => {
                            const record = probeMap[channelKey.name];
                            const count = grantCounts.get(channelKey.name) ?? 0;
                            const failed = record?.status === 'failed';
                            const successful = record?.status === 'ok' || count > 0;
                            const invalidName = !draft.name.trim() || state.keys.some((key) => key.name !== channelKey.name && key.name === draft.name.trim());
                            return editing === channelKey.name ? (
                                <div key={channelKey.name} className="flex flex-wrap items-center gap-2 rounded-xl border border-border p-2">
                                    <Input value={draft.name} onChange={(event) => setDraft({ ...draft, name: event.target.value })} onKeyDown={(event) => { if (event.key === 'Enter') { event.preventDefault(); commit(channelKey.name); } }} placeholder={t('keyName')} aria-label={t('keyName')} aria-invalid={invalidName} className="h-8 w-28 rounded-lg text-xs" />
                                    <Input value={draft.key} onChange={(event) => setDraft({ ...draft, key: event.target.value })} onKeyDown={(event) => { if (event.key === 'Enter') { event.preventDefault(); commit(channelKey.name); } }} placeholder={t('apiKey')} aria-label={t('apiKey')} className="h-8 min-w-20 flex-1 rounded-lg font-mono text-xs" />
                                    <IconButton onClick={() => commit(channelKey.name)} disabled={invalidName} className="size-7" tip={t('save')} aria-label={t('save')}><Check className="size-4" /></IconButton>
                                    <IconButton onClick={() => setEditing(null)} className="size-7" tip={t('cancel')} aria-label={t('cancel')}><X className="size-4" /></IconButton>
                                </div>
                            ) : (
                                <div key={channelKey.name} className="flex items-center gap-2 rounded-xl border border-border px-3 py-2">
                                    <Checkbox checked={selected.has(channelKey.name)} aria-label={t('keySelect', { name: channelKey.name })} onCheckedChange={(checked) => setSelected((prev) => {
                                        const next = new Set(prev);
                                        if (checked) next.add(channelKey.name); else next.delete(channelKey.name);
                                        return next;
                                    })} />
                                    <Tooltip>
                                        <TooltipTrigger asChild>
                                            <span tabIndex={0} aria-label={failed ? t('keyProbeFailed') : successful ? t('keyProbeReady') : t('keyProbeIdle')} className={'size-1.5 shrink-0 rounded-full ' + (failed ? 'bg-destructive' : successful ? 'bg-emerald-500' : 'bg-muted-foreground/35')} />
                                        </TooltipTrigger>
                                        <TooltipContent className="max-w-72 break-words">{failed ? record.error : t(successful ? 'keyProbeReady' : 'keyProbeIdle')}</TooltipContent>
                                    </Tooltip>
                                    <div className="flex min-w-0 flex-1 flex-col sm:flex-row sm:items-center sm:gap-2">
                                        <span className="truncate text-xs font-medium sm:w-24 sm:shrink-0" title={channelKey.name}>{channelKey.name}</span>
                                        <span className="truncate font-mono text-[11px] text-muted-foreground">{channelKey.key ? maskKey(channelKey.key) : t('keyEmpty')}</span>
                                    </div>
                                    <span className="text-xs tabular-nums text-muted-foreground" title={t('keyGrantCount', { count })}>{count}</span>
                                    <Switch checked={channelKey.enabled} onCheckedChange={(checked) => setEnabled([channelKey.name], checked)} aria-label={t('keyToggle', { name: channelKey.name })} />
                                    <IconButton onClick={() => void probe(state, setState, channelKey.name)} disabled={probing || !channelKey.key.trim() || !state.base_url.trim()} className="size-7 shrink-0" tip={t('modelRefresh')} aria-label={t('modelRefresh')}>
                                        <RefreshCw className={'size-3.5 ' + (record?.status === 'probing' ? 'animate-spin' : '')} />
                                    </IconButton>
                                    <IconButton onClick={() => { setDraft({ name: channelKey.name, key: channelKey.key }); setEditing(channelKey.name); }} className="size-7 shrink-0" tip={t('edit')} aria-label={t('edit')}><Pencil className="size-3.5" /></IconButton>
                                    <IconButton onClick={() => remove([channelKey.name])} className="size-7 shrink-0 hover:text-destructive" tip={t('delete')} aria-label={t('delete')}><Trash2 className="size-3.5" /></IconButton>
                                </div>
                            );
                        })}
                    </div>
                </>
            )}
        </div>
    );
}
