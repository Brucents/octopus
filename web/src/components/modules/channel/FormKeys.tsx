import { useId, useState, type Dispatch, type SetStateAction } from 'react';
import { Plus, Trash2, Pencil, Check, RefreshCw, Search, X, Square, Upload } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { Switch } from '@/components/ui/switch';
import { Progress } from '@/components/ui/progress';
import { Tooltip, TooltipTrigger, TooltipContent } from '@/components/ui/tooltip';
import { IconButton } from '@/components/common/IconButton';
import type { ModelProbeController } from './probe';
import { grantKey, type ChannelFormState } from './state';

function maskKey(key: string) {
    return key ? key.slice(0, Math.min(3, Math.floor(key.length / 3))) + '••••' + (key.length > 8 ? key.slice(-4) : '') : '';
}

export function FormKeys({ state, setState, probe }: {
    state: ChannelFormState;
    setState: Dispatch<SetStateAction<ChannelFormState>>;
    probe: ModelProbeController;
}) {
    const t = useTranslations('channel.form');
    const importId = useId();
    const {
        enqueueKeys,
        enqueueKeyNames,
        stopAll,
        probeMap,
        queueProgress,
        renameProbeKey,
        removeProbeKeys,
        clearQueueProgress,
    } = probe;
    const [editing, setEditing] = useState<string | null>(null);
    const [creatingDraft, setCreatingDraft] = useState<{ name: string; key: string } | null>(null);
    const [draft, setDraft] = useState({ name: '', key: '' });
    const [search, setSearch] = useState('');
    const [selected, setSelected] = useState(new Set<string>());
    const [importing, setImporting] = useState(false);
    const [importText, setImportText] = useState('');
    const [imported, setImported] = useState<string[]>([]);

    const grantCounts = new Map(state.keys.map((key) => [key.name, 0]));
    for (const mapKey of state.grants) {
        const keyName = mapKey.split('\0')[1];
        if (grantCounts.has(keyName)) grantCounts.set(keyName, (grantCounts.get(keyName) ?? 0) + 1);
    }
    const enabledNames = state.keys.filter((key) => key.enabled && key.key.trim()).map((key) => key.name);
    const failedNames = state.keys.filter((key) => probeMap[key.name]?.status === 'failed' && key.key.trim()).map((key) => key.name);
    const importedNames = imported.filter((name) => state.keys.some((key) => key.name === name));
    const canProbeAll = !!state.base_url.trim() && enabledNames.length > 0;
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
        if (!original || !name || !keyValue || state.keys.some((key) => key.name !== previous && key.name === name)) return;
        const updatedKey = { ...original, name, key: keyValue };
        if (original.key !== keyValue) {
            removeProbeKeys([previous]);
        } else if (name !== previous) {
            renameProbeKey(previous, name, updatedKey);
        }
        setState((prev) => {
            if (!prev.keys.some((key) => key.name === previous) || prev.keys.some((key) => key.name !== previous && key.name === name)) return prev;
            const grants = new Set(prev.grants);
            if (name !== previous) {
                for (const model of prev.models) {
                    const oldKey = grantKey(model, previous);
                    if (!grants.delete(oldKey)) continue;
                    grants.add(grantKey(model, name));
                }
            }
            return { ...prev, keys: prev.keys.map((key) => key.name === previous ? updatedKey : key), grants };
        });
        setSelected((prev) => {
            const next = new Set(prev);
            if (next.delete(previous)) next.add(name);
            return next;
        });
        setImported((prev) => prev.map((value) => value === previous ? name : value));
        setEditing(null);
        // 新增或替换凭据后直接加入统一探测队列，连续添加或已有批量探测时不会静默跳过。
        if (keyValue && original.key !== keyValue) {
            enqueueKeys([updatedKey]);
        }
    };

    const commitCreate = () => {
        if (!creatingDraft) return;
        const name = creatingDraft.name.trim();
        const keyValue = creatingDraft.key.trim();
        if (!name || !keyValue || state.keys.some((key) => key.name === name)) return;
        const newKey = { id: 0, name, key: keyValue, enabled: true };
        setState((prev) => {
            if (prev.keys.some((key) => key.name === name)) return prev;
            return { ...prev, keys: [...prev.keys, newKey] };
        });
        setCreatingDraft(null);
        if (state.base_url.trim()) {
            enqueueKeys([newKey]);
        }
    };

    const remove = (names: string[]) => {
        const removed = new Set(names);
        removeProbeKeys(names);
        setState((prev) => ({
            ...prev,
            keys: prev.keys.filter((key) => !removed.has(key.name)),
            grants: new Set([...prev.grants].filter((mapKey) => !removed.has(mapKey.split('\0')[1]))),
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
        setCreatingDraft({ name, key: '' });
        setEditing(null);
        setSearch('');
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
        // 导入的凭据直接加入统一探测队列，无需等待前序任务结束。
        if (added.length && state.base_url.trim()) {
            enqueueKeys(added);
        }
    };

    const enqueueByNames = (names: string[]) => {
        enqueueKeyNames(names);
    };

    return (
        <div className="flex h-full min-h-0 flex-col gap-2">
            <div className="flex shrink-0 flex-wrap items-center justify-between gap-1">
                <span className="text-sm font-medium tabular-nums">{t('keys')} ({state.keys.length})</span>
                <div className="flex items-center gap-1">
                    {queueProgress.running ? (
                        <IconButton onClick={stopAll} className="size-8" tip={t('batchProbeStop')} aria-label={t('batchProbeStop')}>
                            <Square className="size-3.5 fill-current" />
                        </IconButton>
                    ) : (
                        <IconButton disabled={!canProbeAll} onClick={() => enqueueByNames(enabledNames)} className="size-8" tip={t('batchProbe')} aria-label={t('batchProbe')}>
                            <RefreshCw className="size-4" />
                        </IconButton>
                    )}
                    <IconButton onClick={() => { setImporting(!importing); setEditing(null); setCreatingDraft(null); }} className={'size-8' + (importing ? ' text-primary hover:text-primary' : '')} tip={t('batchImport')} aria-pressed={importing} aria-label={t('batchImport')}>
                        <Upload className="size-4" />
                    </IconButton>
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
                            <Button type="button" variant="ghost" onClick={() => enqueueByNames(importedNames)} disabled={!state.base_url.trim()} className="h-7 rounded-lg px-2 text-xs">{t('batchProbeNow')}</Button>
                            <IconButton onClick={() => setImported([])} className="size-6" tip={t('dismiss')} aria-label={t('dismiss')}><X className="size-3.5" /></IconButton>
                        </div>
                    )}
                    {(queueProgress.running || queueProgress.failed > 0) && (
                        <div role="status" aria-live="polite" className="flex shrink-0 flex-wrap items-center gap-2 rounded-xl border border-border bg-muted/30 px-3 py-1 text-xs">
                            <Progress value={queueProgress.total ? (queueProgress.completed / queueProgress.total) * 100 : 0} aria-label={t('batchProbe')} className="h-1 w-12 shrink-0" />
                            <span className="mr-auto tabular-nums text-muted-foreground">{t('batchProbeProgress', { completed: queueProgress.completed, total: queueProgress.total, succeeded: queueProgress.succeeded, failed: queueProgress.failed })}</span>
                            {queueProgress.running ? (
                                <Button type="button" variant="ghost" onClick={stopAll} className="h-7 rounded-lg px-2 text-xs">{t('batchProbeStop')}</Button>
                            ) : (
                                <>
                                    <Button type="button" variant="ghost" disabled={!failedNames.length || !state.base_url.trim()} onClick={() => enqueueByNames(failedNames)} className="h-7 rounded-lg px-2 text-xs">{t('batchProbeRetry', { count: failedNames.length })}</Button>
                                    <IconButton onClick={clearQueueProgress} className="size-6" tip={t('dismiss')} aria-label={t('dismiss')}><X className="size-3.5" /></IconButton>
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
                        <div className={'flex min-h-8 shrink-0 flex-wrap items-center gap-1 rounded-lg px-2 text-xs transition-colors ' + (selectedNames.length > 0 ? 'border border-border/60 bg-muted/40' : 'text-muted-foreground')}>
                            <Checkbox checked={allSelected || (selectedVisible > 0 ? 'indeterminate' : false)} disabled={!visibleKeys.length} aria-label={t('keySelectVisible')} onCheckedChange={() => setSelected((prev) => {
                                const next = new Set(prev);
                                for (const key of visibleKeys) { if (allSelected) next.delete(key.name); else next.add(key.name); }
                                return next;
                            })} />
                            {selectedNames.length > 0 ? (
                                <>
                                    <span className="ml-1 font-medium tabular-nums text-foreground">{t('keySelected', { count: selectedNames.length })}</span>
                                    <div className="ml-auto flex items-center gap-0.5">
                                        <Button type="button" variant="ghost" onClick={() => setEnabled(selectedNames, true)} className="h-6 rounded-md px-2 text-xs text-muted-foreground hover:bg-background hover:text-foreground">{t('enabled')}</Button>
                                        <Button type="button" variant="ghost" onClick={() => setEnabled(selectedNames, false)} className="h-6 rounded-md px-2 text-xs text-muted-foreground hover:bg-background hover:text-foreground">{t('keyDisable')}</Button>
                                        <span aria-hidden="true" className="mx-0.5 h-3 w-px bg-border" />
                                        <Button type="button" variant="ghost" onClick={() => remove(selectedNames)} className="h-6 rounded-md px-2 text-xs text-destructive-text hover:bg-destructive/10 hover:text-destructive-text">{t('delete')}</Button>
                                    </div>
                                </>
                            ) : <span className="ml-1">{t('keySelectVisible')}</span>}
                        </div>
                    )}
                    <div className="min-h-0 flex-1 space-y-2 overflow-y-auto overscroll-contain">
                        {creatingDraft && (() => {
                            const invalidNewName = !creatingDraft.name.trim() || state.keys.some((key) => key.name === creatingDraft.name.trim());
                            const invalidNewKey = !creatingDraft.key.trim();
                            return (
                                <div className="flex flex-wrap items-center gap-2 rounded-xl border border-primary/40 bg-muted/20 p-2">
                                    <Input
                                        autoFocus
                                        value={creatingDraft.name}
                                        onChange={(event) => setCreatingDraft({ ...creatingDraft, name: event.target.value })}
                                        onKeyDown={(event) => {
                                            if (event.key === 'Enter') { event.preventDefault(); commitCreate(); }
                                            if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); setCreatingDraft(null); }
                                        }}
                                        placeholder={t('keyName')}
                                        aria-label={t('keyName')}
                                        aria-invalid={invalidNewName}
                                        className="h-8 w-28 rounded-lg text-xs"
                                    />
                                    <Input
                                        value={creatingDraft.key}
                                        onChange={(event) => setCreatingDraft({ ...creatingDraft, key: event.target.value })}
                                        onKeyDown={(event) => {
                                            if (event.key === 'Enter') { event.preventDefault(); commitCreate(); }
                                            if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); setCreatingDraft(null); }
                                        }}
                                        placeholder={t('apiKey')}
                                        aria-label={t('apiKey')}
                                        aria-invalid={invalidNewKey}
                                        className="h-8 min-w-28 flex-1 rounded-lg font-mono text-xs"
                                    />
                                    <IconButton onClick={commitCreate} disabled={invalidNewName || invalidNewKey} className="size-7" tip={t('save')} aria-label={t('save')}><Check className="size-4" /></IconButton>
                                    <IconButton onClick={() => setCreatingDraft(null)} className="size-7" tip={t('cancel')} aria-label={t('cancel')}><X className="size-4" /></IconButton>
                                </div>
                            );
                        })()}
                        {visibleKeys.length === 0 && !creatingDraft && <p className="py-6 text-center text-xs text-muted-foreground">{t(state.keys.length ? 'keyNoMatches' : 'keysRequiredFirst')}</p>}
                        {visibleKeys.map((channelKey) => {
                            const record = probeMap[channelKey.name];
                            const count = grantCounts.get(channelKey.name) ?? 0;
                            const queued = record?.status === 'queued';
                            const keyProbing = record?.status === 'probing';
                            const cancelled = record?.status === 'cancelled';
                            const failed = record?.status === 'failed';
                            const successful = record?.status === 'ok' || (!queued && !keyProbing && !cancelled && !failed && count > 0);
                            const statusLabel = keyProbing ? t('keyProbeProbing')
                                : queued ? t('keyProbeQueued')
                                    : failed ? t('keyProbeFailed')
                                        : cancelled ? t('keyProbeCancelled')
                                            : successful ? t('keyProbeReady') : t('keyProbeIdle');
                            const statusDot = keyProbing ? 'bg-primary animate-pulse'
                                : queued ? 'bg-sky-500 animate-pulse'
                                    : failed ? 'bg-destructive'
                                        : cancelled ? 'bg-amber-500/80'
                                            : successful ? 'bg-emerald-500' : 'bg-muted-foreground/35';
                            const invalidName = !draft.name.trim() || state.keys.some((key) => key.name !== channelKey.name && key.name === draft.name.trim());
                            const invalidKey = !draft.key.trim();
                            return editing === channelKey.name ? (
                                <div key={channelKey.name} className="flex flex-wrap items-center gap-2 rounded-xl border border-border p-2">
                                    <Input
                                        value={draft.name}
                                        onChange={(event) => setDraft({ ...draft, name: event.target.value })}
                                        onKeyDown={(event) => {
                                            if (event.key === 'Enter') { event.preventDefault(); commit(channelKey.name); }
                                            if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); setEditing(null); }
                                        }}
                                        placeholder={t('keyName')}
                                        aria-label={t('keyName')}
                                        aria-invalid={invalidName}
                                        className="h-8 w-28 rounded-lg text-xs"
                                    />
                                    <Input
                                        value={draft.key}
                                        onChange={(event) => setDraft({ ...draft, key: event.target.value })}
                                        onKeyDown={(event) => {
                                            if (event.key === 'Enter') { event.preventDefault(); commit(channelKey.name); }
                                            if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); setEditing(null); }
                                        }}
                                        placeholder={t('apiKey')}
                                        aria-label={t('apiKey')}
                                        aria-invalid={invalidKey}
                                        className="h-8 min-w-28 flex-1 rounded-lg font-mono text-xs"
                                    />
                                    <IconButton onClick={() => commit(channelKey.name)} disabled={invalidName || invalidKey} className="size-7" tip={t('save')} aria-label={t('save')}><Check className="size-4" /></IconButton>
                                    <IconButton onClick={() => setEditing(null)} className="size-7" tip={t('cancel')} aria-label={t('cancel')}><X className="size-4" /></IconButton>
                                </div>
                            ) : (
                                <div key={channelKey.name} className="flex flex-wrap items-center gap-2 rounded-xl border border-border px-3 py-2 sm:flex-nowrap">
                                    <div className="flex min-w-0 flex-1 items-center gap-2">
                                        <Checkbox checked={selected.has(channelKey.name)} aria-label={t('keySelect', { name: channelKey.name })} onCheckedChange={(checked) => setSelected((prev) => {
                                            const next = new Set(prev);
                                            if (checked) next.add(channelKey.name); else next.delete(channelKey.name);
                                            return next;
                                        })} />
                                        <Tooltip>
                                            <TooltipTrigger asChild>
                                                <button type="button" aria-label={statusLabel} className="inline-flex size-5 shrink-0 items-center justify-center rounded-full focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
                                                    <span aria-hidden="true" className={'size-1.5 rounded-full ' + statusDot} />
                                                </button>
                                            </TooltipTrigger>
                                            <TooltipContent className="max-w-72 break-words">{failed ? record.error : statusLabel}</TooltipContent>
                                        </Tooltip>
                                        <div className="flex min-w-0 flex-1 flex-col sm:flex-row sm:items-center sm:gap-2">
                                            <span className="truncate text-xs font-medium sm:w-24 sm:shrink-0" title={channelKey.name}>{channelKey.name}</span>
                                            <span className="truncate font-mono text-[11px] text-muted-foreground">{channelKey.key ? maskKey(channelKey.key) : t('keyEmpty')}</span>
                                        </div>
                                    </div>
                                    <div className="ml-auto flex shrink-0 items-center gap-1.5">
                                        <span className="text-xs tabular-nums text-muted-foreground" title={t('keyGrantCount', { count })}>{count}</span>
                                        <Switch checked={channelKey.enabled} onCheckedChange={(checked) => setEnabled([channelKey.name], checked)} aria-label={t('keyToggle', { name: channelKey.name })} />
                                        <IconButton onClick={() => enqueueKeys([channelKey])} disabled={queued || keyProbing || !channelKey.key.trim() || !state.base_url.trim()} className="size-7 shrink-0" tip={queued ? t('keyProbeQueued') : t('modelRefresh')} aria-label={t('modelRefresh')}>
                                            <RefreshCw className={'size-3.5 ' + (keyProbing ? 'animate-spin' : '')} />
                                        </IconButton>
                                        <IconButton onClick={() => { setCreatingDraft(null); setDraft({ name: channelKey.name, key: channelKey.key }); setEditing(channelKey.name); }} className="size-7 shrink-0" tip={t('edit')} aria-label={t('edit')}><Pencil className="size-3.5" /></IconButton>
                                        <IconButton onClick={() => remove([channelKey.name])} className="size-7 shrink-0 hover:text-destructive-text" tip={t('delete')} aria-label={t('delete')}><Trash2 className="size-3.5" /></IconButton>
                                    </div>
                                </div>
                            );
                        })}
                    </div>
                </>
            )}
        </div>
    );
}
