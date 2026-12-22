import { useEffect, useId, useRef, useState } from 'react';
import { Layers, GripVertical, X, Trash2, ArrowUp, ArrowDown, ArrowRight, ChevronRight } from 'lucide-react';
import { DragDropContext, Draggable, Droppable, type DraggableProvided, type DropResult } from '@hello-pangea/dnd';
import { motion, AnimatePresence } from 'motion/react';
import { useTranslations } from 'use-intl';
import type { Group, GroupKeyStrategy } from '@/api/group';
import { Protocol } from '@/api/channel';
import { cn } from '@/lib/utils';
import { getModelIcon } from '@/lib/model-icons';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { IconButton } from '@/components/common/IconButton';
import { MemberStatus } from './MemberStatus';
import { KeyHealthPopover } from './KeyHealthPopover';
import { aggregateMembers, flattenNodes, getMemberRuntimeState, getNodeKeyPointer, getNodeRuntimeStats, type MemberNode, type RuntimeGroup } from './utils';

export interface SelectedMember {
    id: string;
    channel_grant_id: number;
    channel_model_id: number;
    channel_key_id: number;
    automatic: boolean;
    name: string;
    enabled: boolean;
    channel_id: number;
    channel_name: string;
    key_name: string;
    protocols: number;
    item_id?: number;
}

export function MemberInfo({ member, automaticLabel }: { member: SelectedMember; automaticLabel?: 'automatic' | 'manual' | 'mixed' }) {
    const t = useTranslations('group.form');
    const { Icon, className: iconClassName } = getModelIcon(member.name);
    const source = member.key_name ? member.channel_name + ' · ' + member.key_name : member.channel_name;
    return (
        <>
            <Icon aria-hidden="true" className={cn('shrink-0', iconClassName)} width={18} height={18} />
            <div className="flex flex-col min-w-0 flex-1 gap-0.5">
                <Tooltip>
                    <TooltipTrigger asChild>
                        <span className="w-fit max-w-full text-sm font-medium truncate leading-tight">{member.name}</span>
                    </TooltipTrigger>
                    <TooltipContent side="top" sideOffset={10}>{member.name}</TooltipContent>
                </Tooltip>
                <span className="flex items-center gap-1.5 text-[10px] text-muted-foreground leading-tight">
                    <span className={cn('shrink-0', member.automatic && 'text-primary')}>{t(automaticLabel ?? (member.automatic ? 'automatic' : 'manual'))}</span>
                    <span className="truncate" title={source}>{source}</span>
                </span>
            </div>
        </>
    );
}

export function NodeInfo({ node }: { node: MemberNode }) {
    return <MemberInfo member={{ ...node.members[0], key_name: '', automatic: node.automatic === 'all' }}
        automaticLabel={node.automatic === 'all' ? 'automatic' : node.automatic} />;
}

export function ProtocolTags({ protocols }: { protocols: number }) {
    const t = useTranslations('group.card');
    if (protocols === 0) {
        return <span className="shrink-0 rounded border border-destructive/30 bg-destructive/10 px-1 text-[10px] leading-4 text-destructive-text">{t('missingProtocol')}</span>;
    }
    return [
        { bit: Protocol.OpenAIChatCompletion, label: 'Chat' },
        { bit: Protocol.OpenAIResponse, label: 'Response' },
        { bit: Protocol.AnthropicMessage, label: 'Message' },
    ].map(({ bit, label }) => (protocols & bit) !== 0 && (
        <span key={bit} className="shrink-0 rounded border border-border/60 px-1 text-[10px] leading-4 text-muted-foreground">{label}</span>
    ));
}

function reorderList<T>(list: T[], startIndex: number, endIndex: number): T[] {
    const result = [...list];
    const [removed] = result.splice(startIndex, 1);
    result.splice(endIndex, 0, removed);
    return result;
}

interface MemberListProps {
    members: SelectedMember[];
    onReorder: (members: SelectedMember[]) => void;
    onRemove: (id: string) => void;
    onRemoveNode?: (node: MemberNode) => void;
    onRemoveMembers?: (ids: string[]) => void;
    onActivateNode?: (node: MemberNode) => void;
    keyStrategy?: GroupKeyStrategy;
    group?: Group;
    now?: number;
    autoScrollOnAdd?: boolean;
    removingIds?: Set<string>;
    showConfirmDelete?: boolean;
    layoutScope?: string;
    runtimeGroup?: RuntimeGroup;
}

/* eslint-disable react-hooks/refs -- DnD 的 imperative ref/props 是库要求的渲染接口。 */
function MemberItem({ node, nodes, index, onReorder, onRemove, onRemoveNode, onRemoveMembers, onActivateNode,
    keyStrategy, group, now, isRemoving, showConfirmDelete, layoutScope, dnd, isDragging, runtimeGroup }: {
    node: MemberNode; nodes: MemberNode[]; index: number;
    onReorder: MemberListProps['onReorder']; onRemove: MemberListProps['onRemove'];
    onRemoveNode?: MemberListProps['onRemoveNode']; onRemoveMembers?: MemberListProps['onRemoveMembers'];
    onActivateNode?: MemberListProps['onActivateNode']; keyStrategy: GroupKeyStrategy;
    group?: Group; now: number; isRemoving: boolean; showConfirmDelete: boolean;
    layoutScope: string; dnd: DraggableProvided; isDragging: boolean;
    runtimeGroup?: RuntimeGroup;
}) {
    const t = useTranslations('group');
    const [confirmDelete, setConfirmDelete] = useState(false);
    const [expanded, setExpanded] = useState(false);
    const [search, setSearch] = useState('');
    const single = node.members.length === 1;
    const member = node.members[0];
    const isDisabled = node.members.every((current) => !current.enabled);
    const active = group ? getNodeRuntimeStats(node, group, now).isActive : false;
    const remove = () => {
        if (single) onRemove(member.id);
        else if (onRemoveNode) onRemoveNode(node);
        else onRemoveMembers?.(node.members.map((current) => current.id));
    };
    const moveKey = (memberIndex: number, target: number) => onReorder(flattenNodes(nodes.map((current) => current.key === node.key
        ? { ...current, members: reorderList(current.members, memberIndex, target) } : current)));
    const canActivate = onActivateNode && group?.mode === 'manual';
    const filteredMembers = node.members.map((current, memberIndex) => ({ current, memberIndex }))
        .filter(({ current }) => current.key_name.toLowerCase().includes(search.trim().toLowerCase()));
    const pointer = runtimeGroup ? getNodeKeyPointer(node, runtimeGroup, now, keyStrategy) : undefined;
    const nextMember = pointer?.nextItemId === undefined ? undefined
        : node.members.find((current) => current.item_id === pointer.nextItemId);
    const hasRuntime = !!runtimeGroup && node.members.some((current) => current.item_id !== undefined);
    return (
        <div ref={dnd.innerRef} {...dnd.draggableProps}
            className={cn('rounded-lg grid transition-[grid-template-rows] duration-200', isRemoving ? 'grid-rows-[0fr]' : 'grid-rows-[1fr]')}
            style={{ ...dnd.draggableProps.style, ...(isDragging ? { zIndex: 50, boxShadow: '0 8px 32px rgba(0,0,0,0.15)' } : null) }}>
            <div className={cn('min-h-0 overflow-hidden rounded-lg bg-background transition-opacity duration-200', isRemoving && 'opacity-0')}>
                <div className={cn('flex items-center gap-2 rounded-lg px-2.5 py-2 select-none relative overflow-hidden focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring',
                    isDisabled && 'opacity-60 grayscale', canActivate && 'cursor-pointer')}
                    onClick={() => canActivate && onActivateNode(node)}
                    onKeyDown={(event) => {
                        if (event.target !== event.currentTarget || !canActivate || (event.key !== 'Enter' && event.key !== ' ')) return;
                        event.preventDefault(); onActivateNode(node);
                    }} role={canActivate ? 'button' : undefined} aria-pressed={canActivate ? active : undefined} tabIndex={canActivate ? 0 : undefined}>
                    <div className="p-0.5 rounded touch-none transition-colors cursor-grab active:cursor-grabbing hover:bg-muted"
                        {...dnd.dragHandleProps} onClick={(event) => event.stopPropagation()}>
                        <GripVertical className="size-3.5 text-muted-foreground" />
                    </div>
                    {single ? <MemberInfo member={member} /> : <NodeInfo node={node} />}
                    {group && !single && <KeyHealthPopover node={node} group={group} now={now} />}
                    {group && <MemberStatus group={group} channelModelId={node.channel_model_id}
                        itemId={single ? member.item_id : undefined} channelKeyId={single ? member.channel_key_id : undefined}
                        protocols={member.protocols} now={now} active={active} activeClassName="p-1" />}
                    {!group && <>
                        {!single && <Button type="button" size="xs" variant="ghost" className="h-6 gap-0.5 px-1 text-[10px]"
                            aria-expanded={expanded} onClick={() => setExpanded((prev) => !prev)}>
                            {t('form.keyCount', { count: node.members.length })}<ChevronRight className={cn('size-3 transition-transform', expanded && 'rotate-90')} />
                        </Button>}
                        <IconButton aria-label={t('form.moveTop')} disabled={index === 0 || isRemoving || isDragging}
                            onClick={() => onReorder(flattenNodes(reorderList(nodes, index, 0)))} className="size-6 shrink-0 rounded hover:bg-muted">
                            <ArrowUp className="size-3" />
                        </IconButton>
                        <IconButton aria-label={t('form.moveBottom')} disabled={index === nodes.length - 1 || isRemoving || isDragging}
                            onClick={() => onReorder(flattenNodes(reorderList(nodes, index, nodes.length - 1)))} className="size-6 shrink-0 rounded hover:bg-muted">
                            <ArrowDown className="size-3" />
                        </IconButton>
                    </>}
                    {(!showConfirmDelete || !confirmDelete) && <motion.button
                        layoutId={'delete-btn-member-' + layoutScope + '-' + node.key} type="button"
                        aria-label={single ? t('form.removeMember', { model: member.name, channel: member.channel_name, key: member.key_name })
                            : t('form.removeNode', { model: node.model_name, channel: node.channel_name })}
                        onClick={(event) => { event.stopPropagation(); if (showConfirmDelete) setConfirmDelete(true); else remove(); }}
                        className="p-1 rounded hover:text-destructive-text transition-colors" transition={{ duration: 0.15 }} style={{ pointerEvents: 'auto' }}>
                        <X className="size-3" />
                    </motion.button>}
                    <AnimatePresence>
                        {showConfirmDelete && confirmDelete && <motion.div layoutId={'delete-btn-member-' + layoutScope + '-' + node.key}
                            className="absolute inset-0 flex items-center justify-center gap-2 bg-destructive p-1.5 rounded-lg"
                            onClick={(event) => event.stopPropagation()} transition={{ type: 'spring', stiffness: 400, damping: 30 }}>
                            <button type="button" aria-label={t('detail.actions.cancel')} onClick={() => setConfirmDelete(false)}
                                className="flex h-6 w-6 items-center justify-center rounded-md bg-destructive-foreground/20 text-destructive-foreground hover:bg-destructive-foreground/30">
                                <X className="size-3" />
                            </button>
                            <button type="button" aria-label={t('detail.actions.confirmDelete')} onClick={remove}
                                className="flex-1 h-6 flex items-center justify-center gap-1.5 rounded-md bg-destructive-foreground text-destructive text-xs font-semibold hover:bg-destructive-foreground/90">
                                <Trash2 className="size-3" />
                            </button>
                        </motion.div>}
                    </AnimatePresence>
                </div>
                {!group && !single && expanded && !isDragging && <div className="border-t border-border/40 px-2 pb-2 pt-1.5">
                    <div className="mb-1.5 flex flex-wrap items-center gap-x-2 gap-y-1 px-1 text-[10px] text-muted-foreground">
                        <span className="rounded bg-muted px-1.5 py-0.5 font-medium text-foreground">
                            {t(keyStrategy === 'round_robin' ? 'form.roundRobin' : 'form.priority')}
                        </span>
                        {hasRuntime && pointer?.inactive ? (
                            <span className="truncate">{t('form.manualUnselectedNode')}</span>
                        ) : hasRuntime && nextMember ? (
                            <span className="inline-flex min-w-0 items-center gap-1">
                                <ArrowRight className="size-3 shrink-0 text-primary" />
                                <span className="truncate">{t('form.nextKeySummary', { name: nextMember.key_name })}</span>
                            </span>
                        ) : hasRuntime ? <span>{t('form.noAvailableKey')}</span> : (
                            <span className="truncate">{t(keyStrategy === 'round_robin' ? 'form.roundRobinOrderHint' : 'form.priorityOrderHint')}</span>
                        )}
                        {hasRuntime && pointer?.cursorIndex !== undefined && (
                            <span className="ml-auto tabular-nums">{t('form.pointerPosition', { position: pointer.cursorIndex + 1, total: node.members.length })}</span>
                        )}
                    </div>
                    {node.members.length > 5 && <Input value={search} onChange={(event) => setSearch(event.target.value)}
                        placeholder={t('pool.searchKeys')} aria-label={t('pool.searchKeys')} className="mb-1.5 h-6 rounded-lg text-xs" />}
                    {!filteredMembers.length && <p className="py-2 text-center text-xs text-muted-foreground">{t('pool.empty')}</p>}
                    <div className="space-y-1">
                        {filteredMembers.map(({ current, memberIndex }) => {
                            const runtime = runtimeGroup && current.item_id !== undefined ? getMemberRuntimeState(current, runtimeGroup, now) : undefined;
                            const isCurrent = pointer?.currentItemId !== undefined && current.item_id === pointer.currentItemId;
                            const isNext = pointer?.nextItemId !== undefined && current.item_id === pointer.nextItemId;
                            const statusLabel = runtime ? runtime.status === 'cooling'
                                ? t('pool.cooling', { seconds: Math.ceil((runtime.cooldownUntil - now) / 1000) })
                                : t('pool.' + runtime.status) : '';
                            const statusDot = !runtime ? 'bg-muted-foreground/25' : runtime.status === 'invalid' ? 'bg-destructive'
                                : runtime.status === 'cooling' ? 'bg-orange-500' : runtime.status === 'disabled' ? 'bg-muted-foreground/40' : 'bg-green-500';
                            return (
                                <div key={current.id} className={cn('flex flex-col gap-1 rounded-lg border px-1.5 py-1.5 transition-colors',
                                    isNext ? 'border-primary/30 bg-primary/5' : isCurrent ? 'border-border/50 bg-muted/30' : 'border-transparent hover:bg-muted/40')}>
                                    <div className="flex items-center gap-1.5 min-w-0">
                                        <span className={cn('w-4 shrink-0 text-center font-mono text-[10px] tabular-nums',
                                            isNext ? 'font-semibold text-primary' : 'text-muted-foreground')}>{memberIndex + 1}</span>
                                        {runtimeGroup && (
                                            <span aria-hidden="true" className={cn('size-1.5 shrink-0 rounded-full', statusDot)} />
                                        )}
                                        <span className="min-w-0 flex-1 truncate text-xs" title={current.key_name}>{current.key_name}</span>
                                        <div className="flex shrink-0 items-center gap-0.5">
                                            {keyStrategy === 'priority' && <>
                                                <IconButton aria-label={t('form.moveUp')} disabled={memberIndex === 0} className="size-6 shrink-0"
                                                    onClick={() => moveKey(memberIndex, memberIndex - 1)}><ArrowUp className="size-3" /></IconButton>
                                                <IconButton aria-label={t('form.moveDown')} disabled={memberIndex === node.members.length - 1} className="size-6 shrink-0"
                                                    onClick={() => moveKey(memberIndex, memberIndex + 1)}><ArrowDown className="size-3" /></IconButton>
                                            </>}
                                            <IconButton className="size-6 shrink-0 hover:text-destructive-text" aria-label={t('form.removeMember', { model: current.name, channel: current.channel_name, key: current.key_name })}
                                                onClick={() => onRemove(current.id)}><X className="size-3" /></IconButton>
                                        </div>
                                    </div>
                                    <div className="flex flex-wrap items-center gap-1 pl-5">
                                        {runtime && runtime.status !== 'ok' && (
                                            <Tooltip>
                                                <TooltipTrigger asChild>
                                                    <span
                                                        tabIndex={0}
                                                        className={cn('shrink-0 cursor-help text-[10px]', runtime.status === 'invalid' ? 'text-destructive-text'
                                                            : runtime.status === 'cooling' ? 'text-orange-600 dark:text-orange-400' : 'text-muted-foreground')}
                                                    >
                                                        {statusLabel}
                                                    </span>
                                                </TooltipTrigger>
                                                <TooltipContent className="max-w-64 break-words">{runtime.reason || statusLabel}</TooltipContent>
                                            </Tooltip>
                                        )}
                                        {(isCurrent || isNext) && (
                                            <Badge variant="outline" className={cn('h-4 shrink-0 gap-0.5 rounded px-1 py-0 text-[9px] font-medium',
                                                isNext ? 'border-primary/30 bg-primary/10 text-primary' : 'border-border/60 text-muted-foreground')}>
                                                {isNext && <ArrowRight className="size-2.5" />}
                                                {isCurrent && isNext ? t('form.currentAndNextKey') : isCurrent ? t('form.currentKey') : t('form.nextKey')}
                                            </Badge>
                                        )}
                                        <Badge variant="secondary" className="px-1 py-0 text-[10px]">{t(current.automatic ? 'form.automatic' : 'form.manual')}</Badge>
                                        <ProtocolTags protocols={current.protocols} />
                                    </div>
                                </div>
                            );
                        })}
                    </div>
                </div>}
            </div>
        </div>
    );
}
/* eslint-enable react-hooks/refs */

export function MemberList({ members: currentMembers, onReorder, onRemove, onRemoveNode, onRemoveMembers, onActivateNode,
    keyStrategy = 'priority', group, now = 0, autoScrollOnAdd = true, removingIds = new Set(), showConfirmDelete = true,
    layoutScope: externalLayoutScope, runtimeGroup }: MemberListProps) {
    const [dragMembers, setDragMembers] = useState<SelectedMember[]>();
    const members = dragMembers ?? currentMembers;
    const nodes = aggregateMembers(members);
    const internalLayoutScope = useId();
    const layoutScope = externalLayoutScope ?? internalLayoutScope;
    const scrollContainerRef = useRef<HTMLDivElement | null>(null);
    const prevMemberCountRef = useRef<number>(0);
    const hasMountedRef = useRef(false);
    const isEmpty = members.every((member) => removingIds.has(member.id));
    const t = useTranslations('group');

    useEffect(() => {
        if (hasMountedRef.current && autoScrollOnAdd && members.length > prevMemberCountRef.current) {
            requestAnimationFrame(() => {
                const el = scrollContainerRef.current;
                el?.scrollTo({ top: el.scrollHeight, behavior: 'smooth' });
            });
        }
        hasMountedRef.current = true;
        prevMemberCountRef.current = members.length;
    }, [members.length, autoScrollOnAdd]);

    const handleDragEnd = (result: DropResult) => {
        setDragMembers(undefined);
        const { destination, source } = result;
        if (!destination || destination.index === source.index) return;
        onReorder(flattenNodes(reorderList(nodes, source.index, destination.index)));
    };
    const renderNode = (node: MemberNode, index: number, dnd: DraggableProvided, isDragging: boolean) => (
        <MemberItem node={node} nodes={nodes} index={index} onReorder={onReorder} onRemove={onRemove}
            onRemoveNode={onRemoveNode} onRemoveMembers={onRemoveMembers} onActivateNode={onActivateNode}
            keyStrategy={keyStrategy} group={group} now={now} isRemoving={node.members.every((member) => removingIds.has(member.id))}
            showConfirmDelete={showConfirmDelete} layoutScope={layoutScope} dnd={dnd} isDragging={isDragging} runtimeGroup={runtimeGroup} />
    );
    return (
        <div className="relative h-full min-h-0">
            <div className={cn('absolute inset-0 flex flex-col items-center justify-center gap-2 text-muted-foreground transition-opacity duration-200 ease-out',
                isEmpty ? 'opacity-100' : 'opacity-0 pointer-events-none')}>
                <Layers className="size-10 opacity-40" /><span className="text-sm">{t('card.empty')}</span>
            </div>
            <div className={cn('h-full overflow-y-auto transition-opacity duration-200', isEmpty ? 'opacity-0' : 'opacity-100')} ref={scrollContainerRef}>
                <DragDropContext onDragStart={() => setDragMembers(currentMembers)} onDragEnd={handleDragEnd}>
                    <Droppable droppableId={'members-' + layoutScope}
                        renderClone={(provided, snapshot, rubric) => renderNode(nodes[rubric.source.index], rubric.source.index, provided, snapshot.isDragging)}>
                        {(provided) => (
                            <div ref={provided.innerRef} {...provided.droppableProps} className="p-2 flex flex-col space-y-1.5">
                                {nodes.map((node, index) => (
                                    <Draggable key={node.key} draggableId={node.key} index={index} isDragDisabled={node.members.some((member) => removingIds.has(member.id))}>
                                        {(dnd, snapshot) => renderNode(node, index, dnd, snapshot.isDragging)}
                                    </Draggable>
                                ))}
                                {provided.placeholder}
                            </div>
                        )}
                    </Droppable>
                </DragDropContext>
            </div>
        </div>
    );
}
