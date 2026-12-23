import { useRef, useState, type ReactNode } from 'react';
import { ChevronRight, HelpCircle, Plus, Trash2 } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { ApiError } from '@/api/client';
import { cn } from '@/lib/utils';
import { type GroupMatchRule, type GroupSource, useGroupSources } from '@/api/group';
import { IconButton } from '@/components/common/IconButton';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { FieldError, FieldLabel } from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { MemberInfo, NodeInfo, ProtocolTags, type SelectedMember } from './ItemList';
import { aggregateMembers, blankRule, missingScope, type MemberNode } from './utils';

function MatchPanel({ title, action, children }: { title: ReactNode; action: ReactNode; children: ReactNode }) {
    return (
        <section className="flex min-w-0 flex-col overflow-hidden rounded-xl border border-border/50 bg-muted/30 md:min-h-0">
            <div className="flex shrink-0 flex-wrap items-center justify-between gap-x-2 gap-y-1 border-b border-border/30 bg-muted/50 px-3 py-2">
                <h3 className="flex min-h-6 items-center gap-1 text-sm font-medium">{title}</h3>
                {action}
            </div>
            <div className="space-y-2 p-2 md:min-h-0 md:flex-1 md:overflow-y-auto">
                {children}
            </div>
        </section>
    );
}

function SourcePicker({ sources, rule, onChange }: {
    sources: GroupSource[];
    rule: GroupMatchRule;
    onChange: (rule: GroupMatchRule) => void;
}) {
    const t = useTranslations('group.form');
    const [expanded, setExpanded] = useState(new Set<number>());
    const [search, setSearch] = useState<Record<number, string>>({});
    const channels = new Set(rule.channel_ids);
    const keys = new Set(rule.key_ids);
    const knownChannels = new Set(sources.map((source) => source.id));
    const knownKeys = new Set(sources.flatMap((source) => source.keys.map((key) => key.id)));

    // 只有点选渠道本身才记录渠道 ID。即使逐个选满现有 Key，也保持逐个选择的范围。
    const toggle = (source: GroupSource, keyId?: number) => {
        const channelIds = rule.channel_ids.filter((id) => id !== source.id);
        const sourceKeys = source.keys.map((key) => key.id);
        const otherKeys = rule.key_ids.filter((id) => !sourceKeys.includes(id));
        if (keyId === undefined) {
            if (!channels.has(source.id)) channelIds.push(source.id);
            onChange({ ...rule, channel_ids: channelIds, key_ids: otherKeys });
            return;
        }
        const selected = channels.has(source.id) ? sourceKeys : sourceKeys.filter((id) => keys.has(id));
        const next = selected.includes(keyId) ? selected.filter((id) => id !== keyId) : [...selected, keyId];
        onChange({ ...rule, channel_ids: channelIds, key_ids: [...otherKeys, ...next] });
    };

    return (
        <div className="max-h-56 overflow-y-auto rounded-lg border bg-card px-3 divide-y">
            {sources.length === 0 && <p className="py-3 text-center text-xs text-muted-foreground">{t('noSources')}</p>}
            {sources.map((source) => {
                const all = channels.has(source.id);
                const partial = source.keys.some((key) => keys.has(key.id));
                return (
                    <div key={source.id} className="py-1">
                        <div className="flex items-center gap-2">
                            <label className="flex min-w-0 flex-1 cursor-pointer items-center gap-2 py-1.5 text-sm font-medium">
                                <Checkbox aria-label={source.name} checked={all || (partial ? 'indeterminate' : false)} onCheckedChange={() => toggle(source)} />
                                <span className="truncate" title={source.name}>{source.name}</span>
                            </label>
                            <Button type="button" variant="ghost" size="xs" className="h-6 shrink-0 px-1 text-[10px]"
                                aria-expanded={expanded.has(source.id)} onClick={() => setExpanded((prev) => {
                                    const next = new Set(prev);
                                    if (next.has(source.id)) next.delete(source.id); else next.add(source.id);
                                    return next;
                                })}>
                                {t('chooseKeys', { count: source.keys.length })}
                                <ChevronRight className={cn('size-3 transition-transform', expanded.has(source.id) && 'rotate-90')} />
                            </Button>
                        </div>
                        {expanded.has(source.id) && <div className="pl-5">
                            {source.keys.length > 8 && <Input value={search[source.id] ?? ''}
                                onChange={(event) => setSearch((prev) => ({ ...prev, [source.id]: event.target.value }))}
                                aria-label={t('searchKeys')} placeholder={t('searchKeys')} className="mb-1 h-6 rounded-lg text-xs" />}
                            <div className="grid grid-cols-1 gap-x-2 sm:grid-cols-2">
                                {source.keys.filter((key) => key.name.toLowerCase().includes((search[source.id] ?? '').trim().toLowerCase())).map((key) => (
                                    <label key={key.id} className="flex min-w-0 cursor-pointer items-center gap-2 py-1.5 text-xs">
                                        <Checkbox aria-label={source.name + ' · ' + key.name} checked={all || keys.has(key.id)} onCheckedChange={() => toggle(source, key.id)} />
                                        <span className="truncate" title={key.name}>{key.name}</span>
                                    </label>
                                ))}
                            </div>
                        </div>}
                    </div>
                );
            })}
            {rule.channel_ids.filter((id) => !knownChannels.has(id)).map((id) => (
                <label key={id} className="flex cursor-pointer items-center gap-2 py-2 text-xs text-muted-foreground">
                    <Checkbox checked onCheckedChange={() => onChange({ ...rule, channel_ids: rule.channel_ids.filter((value) => value !== id) })} />
                    {t('deletedChannel', { id })}
                </label>
            ))}
            {rule.key_ids.filter((id) => !knownKeys.has(id)).map((id) => (
                <label key={id} className="flex cursor-pointer items-center gap-2 py-2 text-xs text-muted-foreground">
                    <Checkbox checked onCheckedChange={() => onChange({ ...rule, key_ids: rule.key_ids.filter((value) => value !== id) })} />
                    {t('deletedKey', { id })}
                </label>
            ))}
        </div>
    );
}

export function MatchRules({ rules, onChange, counts, error, onRetry }: {
    rules: GroupMatchRule[];
    onChange: (rules: GroupMatchRule[]) => void;
    counts?: number[];
    error: Error | null;
    onRetry: () => void;
}) {
    const t = useTranslations('group.form');
    const scoped = rules.some((rule) => rule.scope !== 'all');
    const sources = useGroupSources(scoped);
    const lastInput = useRef<HTMLInputElement>(null);
    const addRule = () => {
        onChange([...rules, blankRule()]);
        requestAnimationFrame(() => lastInput.current?.focus());
    };

    // 空行不提交，服务端的序号和计数只对应填写了表达式的行。
    const configured = rules.filter((rule) => rule.match_regex.trim());
    const failedRule = error instanceof ApiError && (error.status === 400 || error.status === 422)
        ? configured[Number(error.message.match(/^rule (\d+):/)?.[1]) - 1]
        : undefined;

    return (
        <MatchPanel
            title={
                <>
                    {t('matchRules')}
                    <Popover>
                        <PopoverTrigger asChild>
                            <IconButton aria-label={t('matchHelp')} className="size-6 rounded-md hover:bg-muted">
                                <HelpCircle className="size-4" />
                            </IconButton>
                        </PopoverTrigger>
                        <PopoverContent align="start" className="space-y-2 rounded-xl p-3 text-sm">
                            <p>{t('matchHint')}</p>
                            <p>{t('scopeHint')}</p>
                        </PopoverContent>
                    </Popover>
                </>
            }
            action={
                <Button type="button" variant="ghost" size="xs" className="text-primary hover:bg-primary/10 hover:text-primary" onClick={addRule}>
                    <Plus />{t('addRule')}
                </Button>
            }
        >
            {rules.map((rule, index) => {
                const change = (next: GroupMatchRule) => onChange(rules.map((current) => current === rule ? next : current));
                const count = counts?.[configured.indexOf(rule)];
                const invalid = failedRule === rule;
                const scopeError = !!rule.match_regex.trim() && missingScope(rule);
                return (
                    <div key={index} className="space-y-2 rounded-lg bg-background p-2.5">
                        <div className="flex items-center gap-2">
                            <FieldLabel htmlFor={'group-match-regex-' + index}>{t('matchRegex')}</FieldLabel>
                            <span className="ml-auto text-xs text-muted-foreground" role="status">
                                {count !== undefined && t('matchCount', { count })}
                            </span>
                            <IconButton
                                aria-label={t('removeRule')}
                                className="size-6 rounded-md hover:bg-muted hover:text-destructive-text"
                                disabled={rules.length === 1 && !rule.match_regex && rule.scope === 'all'}
                                onClick={() => onChange(rules.length === 1 ? [blankRule()] : rules.filter((item) => item !== rule))}
                            >
                                <Trash2 className="size-3.5" />
                            </IconButton>
                        </div>
                        <div className="grid gap-2 sm:grid-cols-[minmax(0,1fr)_auto]">
                            <Input
                                ref={index === rules.length - 1 ? lastInput : undefined}
                                id={'group-match-regex-' + index}
                                value={rule.match_regex}
                                onChange={(event) => change({ ...rule, match_regex: event.target.value })}
                                placeholder={t('matchRegexPlaceholder')}
                                spellCheck={false}
                                autoCapitalize="off"
                                aria-invalid={invalid}
                                aria-describedby={invalid ? 'group-match-error' : undefined}
                                className="rounded-lg bg-card font-mono shadow-none placeholder:font-sans"
                            />
                            <Select value={rule.scope} onValueChange={(value: GroupMatchRule['scope']) => change(value === 'all'
                                ? { ...blankRule(), match_regex: rule.match_regex }
                                : { ...rule, scope: value })}>
                                <SelectTrigger id={'group-match-scope-' + index} aria-label={t('scope')} aria-invalid={scopeError} className="w-full rounded-lg bg-card shadow-none">
                                    <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                    <SelectItem value="all">{t('scopeAll')}</SelectItem>
                                    <SelectItem value="include">{t('scopeInclude')}</SelectItem>
                                    <SelectItem value="exclude">{t('scopeExclude')}</SelectItem>
                                </SelectContent>
                            </Select>
                        </div>
                        {invalid && (
                            <FieldError id="group-match-error" className="text-xs" title={error?.message}>
                                {t(error instanceof ApiError && error.status === 422 ? 'matchTimeout' : 'matchRegexInvalid')}
                            </FieldError>
                        )}
                        {scopeError && <FieldError className="text-xs">{t('scopeRequired')}</FieldError>}
                        {rule.scope !== 'all' && sources.data && (
                            <SourcePicker sources={sources.data} rule={rule} onChange={change} />
                        )}
                    </div>
                );
            })}
            {scoped && sources.isPending && <p className="text-xs text-muted-foreground">{t('loadingSources')}</p>}
            {scoped && sources.isError && (
                <FieldError className="text-xs">
                    <button type="button" className="underline" onClick={() => sources.refetch()}>{t('sourcesRetry')}</button>
                </FieldError>
            )}
            {error && !failedRule && (
                <FieldError className="text-xs" title={error.message}>
                    <button type="button" className="underline" onClick={onRetry}>{t('matchRetry')}</button>
                </FieldError>
            )}
        </MatchPanel>
    );
}

function PreviewNode({ node, previousIds, removed = false }: { node: MemberNode; previousIds: Set<string>; removed?: boolean }) {
    const t = useTranslations('group.form');
    const [expanded, setExpanded] = useState(false);
    const single = node.members.length === 1;
    const added = node.members.filter((member) => !previousIds.has(member.id)).length;
    return (
        <div className={cn('rounded-lg', removed ? 'bg-destructive/5' : 'bg-background')}>
            <div className="flex items-center gap-2 px-2.5 py-2">
                {single ? <MemberInfo member={node.members[0]} /> : <NodeInfo node={node} />}
                {removed ? <span className="shrink-0 text-xs text-destructive-text">{t('removed')}</span>
                    : added > 0 && <span className="shrink-0 text-[10px] text-green-600 dark:text-green-400">{single ? t('added') : t('addedKeys', { count: added })}</span>}
                {!single && <Button type="button" variant="ghost" size="xs" className="h-6 gap-0.5 px-1 text-[10px]"
                    aria-expanded={expanded} onClick={() => setExpanded((prev) => !prev)}>
                    {t('keyCount', { count: node.members.length })}<ChevronRight className={cn('size-3 transition-transform', expanded && 'rotate-90')} />
                </Button>}
            </div>
            {!single && expanded && (
                <div className="border-t border-border/40 px-2 pb-2 pt-1.5">
                    <div className="max-h-56 space-y-1 overflow-y-auto">
                        {node.members.map((member, memberIndex) => {
                            const isAdded = !removed && !previousIds.has(member.id);
                            return (
                                <div
                                    key={member.id}
                                    className={cn(
                                        'flex items-center gap-1.5 rounded-lg border px-1.5 py-1 text-xs transition-colors',
                                        removed
                                            ? 'border-destructive/25 bg-destructive/5'
                                            : isAdded
                                                ? 'border-green-500/30 bg-green-500/5'
                                                : 'border-transparent hover:bg-muted/40',
                                    )}
                                >
                                    <span className="w-4 shrink-0 text-center font-mono text-[10px] tabular-nums text-muted-foreground">
                                        {memberIndex + 1}
                                    </span>
                                    <span className={cn('min-w-0 flex-1 truncate', removed && 'text-muted-foreground line-through')} title={member.key_name}>
                                        {member.key_name}
                                    </span>
                                    {removed ? (
                                        <Badge variant="outline" className="h-4 shrink-0 rounded border-destructive/30 bg-destructive/10 px-1 py-0 text-[9px] font-medium text-destructive-text">
                                            {t('removed')}
                                        </Badge>
                                    ) : isAdded && (
                                        <Badge variant="outline" className="h-4 shrink-0 rounded border-green-500/30 bg-green-500/10 px-1 py-0 text-[9px] font-medium text-green-600 dark:text-green-400">
                                            {t('added')}
                                        </Badge>
                                    )}
                                    <Badge variant="secondary" className="shrink-0 px-1 py-0 text-[10px]">
                                        {t(member.automatic ? 'automatic' : 'picked')}
                                    </Badge>
                                    <ProtocolTags protocols={member.protocols} />
                                </div>
                            );
                        })}
                    </div>
                </div>
            )}
        </div>
    );
}

export function MatchPreview({ members, original, excludedIds, grants, onRestore, matching, ready }: {
    members: SelectedMember[];
    original: SelectedMember[];
    excludedIds: number[];
    grants: Map<number, SelectedMember>;
    onRestore: (id: number) => void;
    matching: boolean;
    ready: boolean;
}) {
    const t = useTranslations('group.form');
    const previousIds = new Set(original.map((member) => member.id));
    const nextIds = new Set(members.map((member) => member.id));
    const removed = original.filter((member) => !nextIds.has(member.id));
    const added = members.filter((member) => !previousIds.has(member.id));
    return (
        <MatchPanel
            title={t('preview')}
            action={
                <span role="status" className="text-xs text-muted-foreground tabular-nums">
                    {matching && t('matching')}
                    {ready && t('changes', { count: members.length, added: added.length, removed: removed.length })}
                </span>
            }
        >
            {ready && (
                <div className="space-y-1.5">
                    {members.length === 0 && <p className="py-3 text-center text-xs text-muted-foreground">{t('noMatches')}</p>}
                    {aggregateMembers(members).map((node) => <PreviewNode key={node.key} node={node} previousIds={previousIds} />)}
                    {aggregateMembers(removed).map((node) => <PreviewNode key={'removed-' + node.key} node={node} previousIds={previousIds} removed />)}
                </div>
            )}
            {excludedIds.length > 0 && (
                <div className="space-y-1.5 border-t pt-2">
                    <p className="px-1 py-1 text-sm font-medium">{t('excluded', { count: excludedIds.length })}</p>
                    {excludedIds.map((id) => {
                        const grant = grants.get(id);
                        return (
                            <div key={id} className="flex items-center gap-2 rounded-lg bg-background px-2.5 py-2">
                                <div className="min-w-0 flex-1 text-sm">
                                    <p className="truncate">{grant?.name ?? t('grantId', { id })}</p>
                                    {grant && <p className="truncate text-xs text-muted-foreground">{grant.channel_name} · {grant.key_name}</p>}
                                </div>
                                <Button type="button" size="xs" variant="outline" onClick={() => onRestore(id)}>{t('restore')}</Button>
                            </div>
                        );
                    })}
                </div>
            )}
        </MatchPanel>
    );
}
