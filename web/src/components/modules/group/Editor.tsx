import { useMemo, useState, type FormEvent } from 'react';
import { Check, ChevronDownIcon, HelpCircle, Plus, Search, Trash2 } from 'lucide-react';
import { useTranslations } from 'use-intl';
import * as AccordionPrimitive from '@radix-ui/react-accordion';
import { useChannelGrantList } from '@/api/channel';
import { type GroupCreateRequest, type GroupKeyStrategy, type GroupMatchRule, type GroupMode, type GroupRelayConfig, useGroupGrantMatches } from '@/api/group';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Field, FieldError, FieldGroup, FieldLabel } from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import { Accordion, AccordionContent, AccordionItem } from '@/components/ui/accordion';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { cn } from '@/lib/utils';
import { getModelIcon } from '@/lib/model-icons';
import type { SelectedMember } from './ItemList';
import { MemberList, ProtocolTags } from './ItemList';
import { MatchRules, MatchPreview } from './MatchRules';
import { aggregateMembers, blankRule, insertMembers, memberInput, missingScope, previewMembers, type MemberNode, type RuntimeGroup } from './utils';

const emptyRules = [blankRule()];

// defaultRelayConfig 提供创建分组时的前端初始配置。
const defaultRelayConfig: GroupRelayConfig = {
    member_max_attempts: 2,
    member_retry_interval_seconds: 1,
    member_non_stream_response_timeout_seconds: 120,
    member_stream_first_event_timeout_seconds: 30,
    member_cooldown_seconds: 60,
    member_affinity_seconds: 0,
    key_cooldown_seconds: 60,
};

interface RelayFieldDef {
    key: keyof GroupRelayConfig;
    label: string;
    hint: string;
    min: number;
}

const RELAY_FIELD_SECTIONS: readonly { title: string; fields: readonly RelayFieldDef[] }[] = [
    {
        title: 'nodeRouting',
        fields: [
            { key: 'member_max_attempts', label: 'retryCount', hint: 'retryCountHint', min: 1 },
            { key: 'member_cooldown_seconds', label: 'cooldown', hint: 'cooldownHint', min: 1 },
            { key: 'member_affinity_seconds', label: 'affinity', hint: 'affinityHint', min: 0 },
        ],
    },
    {
        title: 'requestBackoff',
        fields: [
            { key: 'key_cooldown_seconds', label: 'keyCooldown', hint: 'keyCooldownHint', min: 1 },
            { key: 'member_retry_interval_seconds', label: 'retryInterval', hint: 'retryIntervalHint', min: 1 },
            { key: 'member_non_stream_response_timeout_seconds', label: 'nonStreamTimeout', hint: 'nonStreamTimeoutHint', min: 1 },
            { key: 'member_stream_first_event_timeout_seconds', label: 'streamTimeout', hint: 'streamTimeoutHint', min: 1 },
        ],
    },
];

const RELAY_FIELDS: RelayFieldDef[] = RELAY_FIELD_SECTIONS.flatMap((section) => section.fields);

function parseRelayInt(raw: string, min: number): number | null {
    const trimmed = raw.trim();
    if (!/^\d+$/.test(trimmed)) return null;
    const parsed = Number.parseInt(trimmed, 10);
    return Number.isSafeInteger(parsed) && parsed >= min ? parsed : null;
}

// FieldHelp 渲染配置字段的简短帮助提示。
function FieldHelp({ text }: { text: string }) {
    return (
        <Tooltip>
            <TooltipTrigger asChild>
                <button
                    type="button"
                    aria-label={text}
                    onClick={(event) => event.preventDefault()}
                    className="inline-flex shrink-0 cursor-help items-center justify-center rounded-sm text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                    <HelpCircle className="size-3.5" />
                </button>
            </TooltipTrigger>
            <TooltipContent side="top" sideOffset={8} align="center" className="max-w-72">
                {text}
            </TooltipContent>
        </Tooltip>
    );
}

function ModelPickerNode({ node, selectedById, removingIds, onAdd, onRemove, searchKeyword = '' }: {
    node: MemberNode;
    selectedById: Map<string, SelectedMember>;
    removingIds: Set<string>;
    onAdd: (members: SelectedMember[]) => void;
    onRemove: (id: string) => void;
    searchKeyword?: string;
}) {
    const t = useTranslations('group');
    const [expanded, setExpanded] = useState(false);
    const [collapsedForSearch, setCollapsedForSearch] = useState<string | null>(null);
    const [search, setSearch] = useState('');
    const { Icon, className } = getModelIcon(node.model_name);
    const selected = node.members.filter((member) => selectedById.has(member.id)).length;
    const remaining = node.members.filter((member) => !selectedById.has(member.id));
    const keyMatchedByOuterSearch = Boolean(
        searchKeyword
        && node.members.some((member) => member.key_name.toLowerCase().includes(searchKeyword))
        && !node.channel_name.toLowerCase().includes(searchKeyword)
        && !node.model_name.toLowerCase().includes(searchKeyword),
    );
    const isExpanded = keyMatchedByOuterSearch
        ? collapsedForSearch !== searchKeyword
        : expanded;
    const handleToggleExpand = () => {
        if (keyMatchedByOuterSearch) {
            setCollapsedForSearch((prev) => (prev === searchKeyword ? null : searchKeyword));
        } else {
            setExpanded((prev) => !prev);
        }
    };
    const keyword = search.trim().toLowerCase() || (keyMatchedByOuterSearch ? searchKeyword : '');
    const visibleMembers = node.members
        .map((member, memberIndex) => ({ member, memberIndex }))
        .filter(({ member }) => [member.channel_name, member.name, member.key_name].some((value) => value.toLowerCase().includes(keyword)));
    return (
        <div className="overflow-hidden rounded-lg bg-background">
            <div className="flex items-center gap-1.5 px-2.5 py-2">
                <button
                    type="button"
                    aria-expanded={isExpanded}
                    onClick={handleToggleExpand}
                    className="flex min-w-0 flex-1 items-center gap-2 rounded-md text-left outline-none focus-visible:ring-2 focus-visible:ring-ring"
                >
                    <Icon aria-hidden="true" className={cn('shrink-0', className)} width={16} height={16} />
                    <span className="min-w-0 flex-1 truncate text-sm font-medium" title={node.model_name}>{node.model_name}</span>
                    <span className={cn('shrink-0 text-[10px] tabular-nums', selected > 0 ? 'font-medium text-primary' : 'text-muted-foreground')}>
                        {selected}/{node.members.length}
                    </span>
                </button>
                <Button type="button" variant="ghost" size="xs" className="h-6 shrink-0 gap-0.5 px-1.5 text-[10px]"
                    aria-label={t('form.addAllModel', { model: node.model_name })} disabled={!remaining.length}
                    onClick={() => onAdd(remaining)}>
                    {remaining.length ? <><Plus className="size-3" />{t('form.allKeys')}</> : <Check className="size-3 text-primary" />}
                </Button>
                <Button type="button" variant="ghost" size="xs" className="size-6 shrink-0 p-0"
                    aria-label={t('form.expandKeys')} aria-expanded={isExpanded} onClick={handleToggleExpand}>
                    <ChevronDownIcon className={cn('size-3.5 transition-transform', isExpanded && 'rotate-180')} />
                </Button>
            </div>
            {isExpanded && (
                <div className="border-t border-border/40 px-2 pb-2 pt-1.5">
                    {node.members.length > 6 && (
                        <Input value={search} onChange={(event) => setSearch(event.target.value)}
                            aria-label={t('pool.searchKeys')} placeholder={t('pool.searchKeys')}
                            className="mb-1.5 h-6 rounded-lg text-xs" />
                    )}
                    {visibleMembers.length === 0 ? (
                        <p className="py-2 text-center text-xs text-muted-foreground">{t('pool.empty')}</p>
                    ) : (
                        <div className="max-h-56 space-y-1 overflow-y-auto">
                            {visibleMembers.map(({ member, memberIndex }) => {
                                const selectedMember = selectedById.get(member.id);
                                const isSelected = selectedMember !== undefined;
                                const isRemoving = removingIds.has(member.id);
                                return (
                                    <button
                                        key={member.id}
                                        type="button"
                                        role="checkbox"
                                        aria-checked={isSelected}
                                        disabled={isRemoving}
                                        onClick={() => (isSelected ? onRemove(member.id) : onAdd([member]))}
                                        className="flex w-full min-w-0 items-center gap-1.5 rounded-lg border border-transparent px-1.5 py-1 text-left text-xs transition-colors outline-none hover:bg-muted/40 focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-50"
                                    >
                                        <span className="w-4 shrink-0 text-center font-mono text-[10px] tabular-nums text-muted-foreground">
                                            {memberIndex + 1}
                                        </span>
                                        <span className={cn('min-w-0 flex-1 truncate', isSelected ? 'text-foreground' : 'text-muted-foreground')} title={member.key_name}>
                                            {member.key_name}
                                        </span>
                                        {selectedMember && (
                                            <Badge variant="secondary" className="shrink-0 px-1 py-0 text-[10px]">
                                                {t(selectedMember.automatic ? 'form.automatic' : 'form.picked')}
                                            </Badge>
                                        )}
                                        <ProtocolTags protocols={member.protocols} />
                                        <span aria-hidden="true" className="flex size-5 shrink-0 items-center justify-center">
                                            {isSelected ? <Check className="size-3 text-primary" /> : <Plus className="size-3 text-muted-foreground" />}
                                        </span>
                                    </button>
                                );
                            })}
                        </div>
                    )}
                </div>
            )}
        </div>
    );
}

function ModelPickerSection({ grantMembers, selectedById, removingIds, onAdd, onRemove }: {
    grantMembers: SelectedMember[];
    selectedById: Map<string, SelectedMember>;
    removingIds: Set<string>;
    onAdd: (members: SelectedMember[]) => void;
    onRemove: (id: string) => void;
}) {
    const t = useTranslations('group');
    const tCommon = useTranslations('common');
    const [searchKeyword, setSearchKeyword] = useState('');
    const [openChannels, setOpenChannels] = useState<string[]>([]);
    const normalizedSearch = searchKeyword.trim().toLowerCase();
    const channels = useMemo(() => {
        const byChannel = new Map<number, { id: number; name: string; nodes: MemberNode[] }>();
        for (const node of aggregateMembers(grantMembers)) {
            let channel = byChannel.get(node.channel_id);
            if (!channel) {
                channel = { id: node.channel_id, name: node.channel_name, nodes: [] };
                byChannel.set(node.channel_id, channel);
            }
            channel.nodes.push(node);
        }
        return [...byChannel.values()];
    }, [grantMembers]);
    const filteredChannels = channels.map((channel) => ({ ...channel, nodes: channel.nodes.filter((node) =>
        [node.channel_name, node.model_name, ...node.members.map((member) => member.key_name)]
            .some((value) => value.toLowerCase().includes(normalizedSearch))) })).filter((channel) => channel.nodes.length);
    const activeAccordionValues = normalizedSearch
        ? filteredChannels.map((channel) => 'channel-' + channel.id)
        : openChannels;

    return (
        <div className="rounded-xl border border-border/50 bg-muted/30 flex flex-col min-h-0">
            <div className="flex items-center justify-between gap-2 px-3 py-2 border-b border-border/30 bg-muted/50">
                <span className="text-sm font-medium text-foreground">{t('form.addItem')}</span>
                <div className="relative w-full max-w-30">
                    <Search className="pointer-events-none absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" />
                    <Input value={searchKeyword} onChange={(event) => setSearchKeyword(event.target.value)}
                        className="h-6 rounded-lg border-border/60 bg-background/70 pl-7 pr-2 text-xs shadow-none"
                        aria-label={t('form.searchMembers')} />
                </div>
            </div>
            <div className="flex-1 min-h-0 overflow-y-auto p-2">
                {filteredChannels.length === 0 ? (
                    <div className="flex h-full min-h-24 items-center justify-center px-3 text-xs text-muted-foreground">
                        {normalizedSearch ? tCommon('noMatches') : tCommon('empty')}
                    </div>
                ) : (
                    <Accordion
                        type="multiple"
                        value={activeAccordionValues}
                        onValueChange={(values) => {
                            if (!normalizedSearch) setOpenChannels(values);
                        }}
                        className="w-full space-y-2"
                    >
                        {filteredChannels.map((channel) => {
                            const grants = channel.nodes.flatMap((node) => node.members);
                            const selectedCount = grants.filter((member) => selectedById.has(member.id)).length;
                            return <AccordionItem key={channel.id} value={'channel-' + channel.id}>
                                <AccordionPrimitive.Header className="rounded-lg bg-muted sticky top-0 z-10 flex px-2 overflow-hidden">
                                    <AccordionPrimitive.Trigger className="flex flex-1 min-w-0 items-center gap-4 py-4 text-left text-sm transition-all outline-none focus-visible:ring-[3px] [&[data-state=open]>svg]:rotate-180">
                                        <span className="min-w-0 flex-1 truncate">{channel.name}</span>
                                        <span className="text-xs text-muted-foreground shrink-0">{selectedCount}/{grants.length}</span>
                                        <ChevronDownIcon className="text-muted-foreground pointer-events-none size-4 shrink-0 transition-transform duration-200" />
                                    </AccordionPrimitive.Trigger>
                                </AccordionPrimitive.Header>
                                <AccordionContent className="space-y-1.5 px-2 pt-2">
                                    {channel.nodes.map((node) => (
                                        <ModelPickerNode
                                            key={node.key}
                                            node={node}
                                            selectedById={selectedById}
                                            removingIds={removingIds}
                                            onAdd={onAdd}
                                            onRemove={onRemove}
                                            searchKeyword={normalizedSearch}
                                        />
                                    ))}
                                </AccordionContent>
                            </AccordionItem>;
                        })}
                    </Accordion>
                )}
            </div>
        </div>
    );
}

function SortSection({
    members,
    onReorder,
    onRemove,
    removingIds,
    onClear,
    keyStrategy,
    onRemoveMembers,
    runtimeGroup,
    now,
}: {
    members: SelectedMember[];
    onReorder: (members: SelectedMember[]) => void;
    onRemove: (id: string) => void;
    removingIds: Set<string>;
    onClear: () => void;
    keyStrategy: GroupKeyStrategy;
    onRemoveMembers: (ids: string[]) => void;
    runtimeGroup?: RuntimeGroup;
    now: number;
}) {
    const t = useTranslations('group');
    const nodeCount = aggregateMembers(members).length;

    return (
        <div className="rounded-xl border border-border/50 bg-muted/30 flex flex-col min-h-0">
            <div className="flex items-center justify-between px-3 py-2 border-b border-border/30 bg-muted/50">
                <span className="text-sm font-medium text-foreground">
                    {t('form.items')}
                    {members.length > 0 && (
                        <span className="ml-1.5 text-xs text-muted-foreground font-normal">
                            ({nodeCount < members.length ? t('form.nodeKeyCount', { nodes: nodeCount, keys: members.length }) : members.length})
                        </span>
                    )}
                </span>
                <button
                    type="button"
                    onClick={onClear}
                    disabled={members.length === 0}
                    className={cn(
                        'flex items-center gap-1 px-2 py-1 rounded-lg text-xs font-medium transition-colors',
                        members.length === 0
                            ? 'text-muted-foreground/50 cursor-not-allowed'
                            : 'hover:bg-muted text-muted-foreground hover:text-foreground'
                    )}
                >
                    <Trash2 className="size-3.5" />
                    <span>{t('form.clear')}</span>
                </button>
            </div>

            <div className="flex-1 min-h-0">
                <MemberList
                    members={members}
                    onReorder={onReorder}
                    onRemove={onRemove}
                    onRemoveMembers={onRemoveMembers}
                    keyStrategy={keyStrategy}
                    removingIds={removingIds}
                    showConfirmDelete={false}
                    runtimeGroup={runtimeGroup}
                    now={now}
                />
            </div>
        </div>
    );
}

export function GroupEditor({
    initial,
    liveGroup,
    now = 0,
    submitText,
    submittingText,
    isSubmitting,
    onSubmit,
    onCancel,
}: {
    initial?: Omit<GroupCreateRequest, 'items' | 'key_strategy'> & { key_strategy?: GroupKeyStrategy; members: SelectedMember[] };
    liveGroup?: RuntimeGroup;
    now?: number;
    submitText: string;
    submittingText: string;
    isSubmitting: boolean;
    onSubmit: (values: GroupCreateRequest, membersEdited: boolean) => void;
    onCancel?: () => void;
}) {
    const t = useTranslations('group');
    const grants = useChannelGrantList();
    const grantMembers = useMemo<SelectedMember[]>(() => (grants.data ?? []).map((grant) => ({
        id: String(grant.id),
        channel_grant_id: grant.id,
        channel_model_id: grant.channel_model_id,
        channel_key_id: grant.channel_key_id,
        automatic: false,
        name: grant.model_name,
        enabled: grant.available,
        channel_id: grant.channel_id,
        channel_name: grant.channel_name,
        key_name: grant.key_name,
        protocols: grant.protocols,
    })), [grants.data]);
    const grantsById = useMemo(() => new Map(grantMembers.map((member) => [member.channel_grant_id, member])), [grantMembers]);

    // 只在本地记录编辑过的字段，未编辑的规则和排除项继续跟随其他会话的变更。
    const [editedName, setGroupName] = useState<string>();
    const [editedMode, setMode] = useState<GroupMode>();
    const [editedKeyStrategy, setKeyStrategy] = useState<GroupKeyStrategy>();
    const [editedRelayDrafts, setEditedRelayDrafts] = useState<Partial<Record<keyof GroupRelayConfig, string>>>({});
    const [editedRules, setDraftRules] = useState<GroupMatchRule[]>();
    const [exclusionChanges, setExclusionChanges] = useState(new Map<number, boolean>());
    const [editedMembers, setEditedMembers] = useState<SelectedMember[]>();
    const [removingIds, setRemovingIds] = useState<Set<string>>(new Set());

    const groupName = editedName ?? initial?.name ?? '';
    const mode = editedMode ?? initial?.mode ?? 'manual';
    const keyStrategy = editedKeyStrategy ?? (initial ? initial.key_strategy ?? 'priority' : 'round_robin');
    const baseRelayConfig: GroupRelayConfig = { ...defaultRelayConfig, ...initial?.relay_config };
    const relayFieldErrors = new Set<keyof GroupRelayConfig>();
    const relayConfig: GroupRelayConfig = { ...baseRelayConfig };
    for (const field of RELAY_FIELDS) {
        const draft = editedRelayDrafts[field.key];
        if (draft === undefined) continue;
        const parsed = parseRelayInt(draft, field.min);
        if (parsed === null) {
            relayFieldErrors.add(field.key);
        } else {
            relayConfig[field.key] = parsed;
        }
    }
    const relayValid = relayFieldErrors.size === 0;
    const draftRules = editedRules ?? (initial?.match_rules.length ? initial.match_rules : emptyRules);
    const excluded = new Set(initial?.excluded_grant_ids);
    for (const [id, exclude] of exclusionChanges) {
        if (exclude) excluded.add(id);
        else excluded.delete(id);
    }
    const excludedIds = [...excluded];
    const changeExclusions = (ids: Iterable<number>, exclude: boolean) => {
        setExclusionChanges((prev) => {
            const next = new Map(prev);
            for (const id of ids) next.set(id, exclude);
            return next;
        });
    };

    const rules = useMemo(() => draftRules
        .filter((rule) => rule.match_regex.trim())
        .map((rule) => ({ ...rule, match_regex: rule.match_regex.trim() })), [draftRules]);
    const scopeMissing = rules.some(missingScope);
    const matches = useGroupGrantMatches(rules, !scopeMissing);
    const matchedIds = useMemo(() => new Set(matches.data?.grant_ids), [matches.data]);
    const matching = rules.length > 0 && !scopeMissing && (matches.isPending || matches.isFetching || grants.isFetching);
    const previewReady = rules.length === 0 || (!scopeMissing && matches.isSuccess && grants.isSuccess && !matching);
    // 规则预览不改写手动编辑的顺序，来回修改正则也不会丢掉原来的位置。
    const baseMembers = editedMembers ?? initial?.members ?? [];
    const selectedMembers = previewReady
        ? previewMembers(baseMembers, grants.isSuccess ? grantsById : undefined, matchedIds, excludedIds)
        : baseMembers;
    const selectedById = new Map(selectedMembers.map((member) => [member.id, member]));

    const handleAddMembers = (members: SelectedMember[]) => {
        setEditedMembers(insertMembers(selectedMembers, members));
        changeExclusions(members.map((member) => member.channel_grant_id), false);
    };

    const handleRemoveMembers = (ids: string[]) => {
        const removed = selectedMembers.filter((member) => ids.includes(member.id) && !removingIds.has(member.id));
        if (!removed.length) return;
        const removedIds = new Set(removed.map((member) => member.id));
        setRemovingIds((prev) => new Set([...prev, ...removedIds]));
        setTimeout(() => {
            // 自动项保留本地位置，通过排除标记隐藏；恢复后仍回到原来的节点位置。
            setEditedMembers((prev) => (prev ?? selectedMembers).filter((member) => !removedIds.has(member.id) || member.automatic));
            changeExclusions(removed.filter((member) => member.automatic || matchedIds.has(member.channel_grant_id))
                .map((member) => member.channel_grant_id), true);
            setRemovingIds((prev) => new Set([...prev].filter((id) => !removedIds.has(id))));
        }, 200);
    };
    const handleRemoveMember = (id: string) => handleRemoveMembers([id]);

    const handleClearMembers = () => {
        setEditedMembers([]);
        changeExclusions(matchedIds, true);
    };

    const isValid = groupName.trim() !== '' && (initial !== undefined || selectedMembers.length > 0 || rules.length > 0)
        && previewReady && relayValid && !removingIds.size;

    const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        if (!isValid || isSubmitting) return;
        onSubmit({
            name: groupName,
            match_rules: rules,
            excluded_grant_ids: rules.length ? excludedIds : [],
            mode,
            key_strategy: keyStrategy,
            relay_config: relayConfig,
            items: selectedMembers.map(memberInput),
        }, editedMembers !== undefined);
    };

    return (
        <form onSubmit={handleSubmit} className="flex flex-col h-full min-h-0 ">
            <div className="flex-1 min-h-0 overflow-hidden px-1">
                <FieldGroup className="gap-3 flex flex-col min-h-0 h-full">
                    <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3 sm:gap-3">
                        <Field className="col-span-2 sm:col-span-1">
                            <FieldLabel htmlFor="group-name">{t('form.name')}</FieldLabel>
                            <Input
                                id="group-name"
                                value={groupName}
                                onChange={(e) => setGroupName(e.target.value)}
                                className="rounded-xl"
                            />
                        </Field>
                        <Field>
                            <FieldLabel htmlFor="group-mode">
                                {t('form.mode')}
                                <FieldHelp text={t('form.modeHint')} />
                            </FieldLabel>
                            <Select
                                value={mode}
                                onValueChange={(value) => setMode(value as GroupMode)}
                            >
                                <SelectTrigger id="group-mode" className="w-full rounded-xl">
                                    <SelectValue />
                                </SelectTrigger>
                                <SelectContent className="rounded-xl">
                                    <SelectItem value="manual" className="rounded-xl">{t('form.manual')}</SelectItem>
                                    <SelectItem value="failover" className="rounded-xl">{t('form.failover')}</SelectItem>
                                </SelectContent>
                            </Select>
                        </Field>
                        <Field>
                            <FieldLabel htmlFor="group-key-strategy">
                                {t('form.keyStrategy')}
                                <FieldHelp text={t('form.keyStrategyHint')} />
                            </FieldLabel>
                            <Select value={keyStrategy} onValueChange={(value) => setKeyStrategy(value as GroupKeyStrategy)}>
                                <SelectTrigger id="group-key-strategy" className="w-full rounded-xl"><SelectValue /></SelectTrigger>
                                <SelectContent className="rounded-xl">
                                    <SelectItem value="round_robin">{t('form.roundRobin')}</SelectItem>
                                    <SelectItem value="priority">{t('form.priority')}</SelectItem>
                                </SelectContent>
                            </Select>
                        </Field>
                    </div>

                    <Tabs defaultValue="members" className="flex flex-1 min-h-0">
                        <TabsList className="grid w-full shrink-0 grid-cols-3 max-sm:[&>button]:px-1 max-sm:[&>button]:text-xs">
                            <TabsTrigger value="members">{t('form.members')}</TabsTrigger>
                            <TabsTrigger
                                value="match"
                                className={cn(!previewReady && !matching && 'text-destructive-text dark:text-destructive-text data-[state=active]:text-destructive-text')}
                            >
                                {t('form.autoMatch')}
                            </TabsTrigger>
                            <TabsTrigger
                                value="relay"
                                className={cn(!relayValid && 'text-destructive-text dark:text-destructive-text data-[state=active]:text-destructive-text')}
                            >
                                {t('form.relay')}
                            </TabsTrigger>
                        </TabsList>
                        {grants.isError && (
                            <FieldError className="text-xs">
                                <button type="button" className="underline" onClick={() => grants.refetch()}>
                                    {t('form.grantsRetry')}
                                </button>
                            </FieldError>
                        )}

                        <TabsContent value="members" className="min-h-0 overflow-y-auto md:overflow-hidden">
                            <div inert={!previewReady} className="grid min-h-0 grid-cols-1 gap-3 md:h-full md:grid-cols-2 md:grid-rows-1 md:gap-4 [&>*]:min-h-44 md:[&>*]:min-h-0 inert:opacity-60">
                                <ModelPickerSection
                                    grantMembers={grantMembers}
                                    selectedById={selectedById}
                                    removingIds={removingIds}
                                    onAdd={handleAddMembers}
                                    onRemove={handleRemoveMember}
                                />
                                <SortSection
                                    members={selectedMembers}
                                    onReorder={setEditedMembers}
                                    onRemove={handleRemoveMember}
                                    onRemoveMembers={handleRemoveMembers}
                                    keyStrategy={keyStrategy}
                                    removingIds={removingIds}
                                    onClear={handleClearMembers}
                                    runtimeGroup={liveGroup}
                                    now={now}
                                />
                            </div>
                        </TabsContent>

                        <TabsContent value="match" className="min-h-0 overflow-y-auto md:overflow-hidden">
                            <div className="grid grid-cols-1 gap-3 md:h-full md:grid-cols-2 md:grid-rows-1 md:gap-4">
                                <MatchRules
                                    rules={draftRules}
                                    onChange={setDraftRules}
                                    counts={previewReady ? matches.data?.counts : undefined}
                                    error={matches.error}
                                    onRetry={() => matches.refetch()}
                                />
                                <MatchPreview
                                    members={selectedMembers}
                                    original={initial?.members ?? []}
                                    excludedIds={excludedIds}
                                    grants={grantsById}
                                    onRestore={(id) => changeExclusions([id], false)}
                                    matching={matching}
                                    ready={previewReady}
                                />
                            </div>
                        </TabsContent>

                        <TabsContent value="relay" className="min-h-0 overflow-y-auto px-1">
                            <div className="space-y-3">
                                {RELAY_FIELD_SECTIONS.map((section) => (
                                    <section key={section.title} className="space-y-3 rounded-xl border border-border/50 bg-muted/30 p-3">
                                        <h3 className="text-sm font-medium">{t('form.' + section.title)}</h3>
                                        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                                            {section.fields.map(({ key, label, hint, min }) => {
                                                const draftValue = editedRelayDrafts[key] ?? String(baseRelayConfig[key]);
                                                const invalid = relayFieldErrors.has(key);
                                                return (
                                                    <Field key={key}>
                                                        <FieldLabel htmlFor={'group-' + key}>
                                                            {t('form.' + label)}<FieldHelp text={t('form.' + hint)} />
                                                        </FieldLabel>
                                                        <Input
                                                            id={'group-' + key}
                                                            type="text"
                                                            inputMode="numeric"
                                                            value={draftValue}
                                                            aria-invalid={invalid || undefined}
                                                            className="rounded-xl tabular-nums"
                                                            onChange={(event) => {
                                                                setEditedRelayDrafts((prev) => ({ ...prev, [key]: event.target.value }));
                                                            }}
                                                            onBlur={() => {
                                                                const current = editedRelayDrafts[key];
                                                                if (current === undefined) return;
                                                                const parsed = parseRelayInt(current, min);
                                                                if (parsed !== null) {
                                                                    setEditedRelayDrafts((prev) => ({ ...prev, [key]: String(parsed) }));
                                                                }
                                                            }}
                                                        />
                                                    </Field>
                                                );
                                            })}
                                        </div>
                                    </section>
                                ))}
                                <p className="px-1 text-xs leading-relaxed text-muted-foreground" role="status">
                                    {t(mode === 'manual' ? 'form.manualSummary' : 'form.failoverSummary', {
                                        strategy: t(keyStrategy === 'round_robin' ? 'pool.roundRobin' : 'pool.priority'),
                                        attempts: relayConfig.member_max_attempts,
                                        cooldown: relayConfig.member_cooldown_seconds,
                                        keyCooldown: relayConfig.key_cooldown_seconds,
                                    })}
                                </p>
                            </div>
                        </TabsContent>
                    </Tabs>
                </FieldGroup>
            </div>

            <div className="pt-3 mt-auto shrink-0">
                <div className="flex gap-2">
                    {onCancel && (
                        <Button type="button" variant="secondary" className="flex-1 rounded-xl h-10" onClick={onCancel}>
                            {t('detail.actions.cancel')}
                        </Button>
                    )}
                    <Button
                        type="submit"
                        disabled={!isValid || isSubmitting}
                        className="flex-1 rounded-xl h-10"
                    >
                        {isSubmitting ? submittingText : submitText}
                    </Button>
                </div>
            </div>
        </form>
    );
}
