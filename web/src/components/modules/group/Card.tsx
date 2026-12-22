import { memo, useState, useMemo, useCallback } from 'react';
import { Trash2, X, Pencil, Lock, ListOrdered, Repeat } from 'lucide-react';
import { motion, AnimatePresence } from 'motion/react';
import { type Group, type GroupCreateRequest, type GroupUpdateRequest, useDeleteGroup, useUpdateGroup } from '@/api/group';
import { useTranslations } from 'use-intl';
import { toast } from 'sonner';
import { CopyIconButton } from '@/components/common/CopyButton';
import { IconButton } from '@/components/common/IconButton';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { cn } from '@/lib/utils';
import type { SelectedMember } from './ItemList';
import { MemberList } from './ItemList';
import { GroupEditor } from './Editor';
import { getMemberRuntimeState, getNodeRuntimeStats, memberInput, type MemberNode } from './utils';
import {
    MorphingDialog,
    MorphingDialogContainer,
    MorphingDialogContent,
    MorphingDialogDescription,
    MorphingDialogTrigger,
    useMorphingDialog,
} from '@/components/ui/morphing-dialog';

interface EditDialogContentProps {
    group: Group;
    displayMembers: SelectedMember[];
    now: number;
    isSubmitting: boolean;
    onSubmit: (values: GroupCreateRequest, membersEdited: boolean, onDone: () => void) => void;
}

function EditDialogContent({ group, displayMembers, now, isSubmitting, onSubmit }: EditDialogContentProps) {
    const { setIsOpen } = useMorphingDialog();
    const t = useTranslations('group');
    return (
        <MorphingDialogDescription className="flex-1 min-h-0 overflow-hidden">
            <GroupEditor
                key={`edit-group-${group.id}`}
                liveGroup={group}
                now={now}
                initial={{
                    name: group.name,
                    match_rules: group.match_rules,
                    excluded_grant_ids: group.excluded_grant_ids,
                    mode: group.mode,
                    key_strategy: group.key_strategy,
                    relay_config: group.relay_config,
                    members: displayMembers,
                }}
                submitText={t('detail.actions.save')}
                submittingText={t('create.submitting')}
                isSubmitting={isSubmitting}
                onCancel={() => setIsOpen(false)}
                onSubmit={(values, membersEdited) => onSubmit(values, membersEdited, () => setIsOpen(false))}
            />
        </MorphingDialogDescription>
    );
}

// RouteModeBar 复用编辑器与匹配规则面板的眉栏语言，在成员列表顶部展示路由模式与凭据调度策略；悬停可查看完整说明。
function RouteModeBar({ mode, keyStrategy }: { mode: Group['mode']; keyStrategy: Group['key_strategy'] }) {
    const t = useTranslations('group.form');
    const failover = mode === 'failover';
    const roundRobin = keyStrategy === 'round_robin';
    return (
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border/40 bg-muted/50 px-2.5 py-1.5 text-[11px] leading-none">
            <Tooltip>
                <TooltipTrigger asChild>
                    <span
                        tabIndex={0}
                        className={cn(
                            'inline-flex min-w-0 items-center gap-1.5 rounded font-semibold outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50',
                            failover ? 'text-primary' : 'text-foreground/80'
                        )}
                    >
                        {failover ? (
                            <span aria-hidden="true" className="inline-flex shrink-0 items-center gap-0.5">
                                <span className="size-1.5 rounded-full bg-primary" />
                                <span className="h-px w-1.5 bg-primary/40" />
                                <span className="size-1.5 rounded-full bg-primary/35" />
                                <span className="h-px w-1.5 bg-primary/40" />
                                <span className="size-1.5 rounded-full bg-primary/20" />
                            </span>
                        ) : (
                            <Lock aria-hidden="true" className="size-3 shrink-0 text-muted-foreground" />
                        )}
                        <span className="truncate">{t(failover ? 'failover' : 'manual')}</span>
                    </span>
                </TooltipTrigger>
                <TooltipContent side="top" sideOffset={10} className="max-w-64 break-words">
                    {t('modeHint')}
                </TooltipContent>
            </Tooltip>

            <Tooltip>
                <TooltipTrigger asChild>
                    <span
                        tabIndex={0}
                        className="inline-flex shrink-0 items-center gap-1 rounded text-[10.5px] text-muted-foreground outline-none transition-colors hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50"
                    >
                        {roundRobin ? <Repeat aria-hidden="true" className="size-3" /> : <ListOrdered aria-hidden="true" className="size-3" />}
                        <span>{t(roundRobin ? 'roundRobin' : 'priority')}</span>
                    </span>
                </TooltipTrigger>
                <TooltipContent side="top" sideOffset={10} className="max-w-64 break-words">
                    {t('keyStrategyHint')}
                </TooltipContent>
            </Tooltip>
        </div>
    );
}

// GroupCard 渲染分组卡片：头部保持纯净对齐，成员容器眉栏展示路由模式与凭据调度策略。
export const GroupCard = memo(function GroupCard({ group, now }: { group: Group; now: number }) {
    const t = useTranslations('group');
    const updateGroup = useUpdateGroup();
    const activateItem = useUpdateGroup(); // 与配置提交分开持有: 共用一个实例会让点选成员点亮编辑弹窗的提交态。
    const deleteGroup = useDeleteGroup();

    const [confirmDelete, setConfirmDelete] = useState(false);
    const [pendingOrder, setPendingOrder] = useState<SelectedMember[]>();

    // 成员的名称, 所属渠道与可用性由后端随分组给出, 此处只做展示形状的转换。
    // 不可用的成员同样列出: 否则用户看不到它的存在也就无法移除。
    const displayMembers = useMemo((): SelectedMember[] =>
        (group.items || []).map((item) => ({
            id: String(item.channel_grant_id),
            channel_grant_id: item.channel_grant_id,
            channel_model_id: item.channel_model_id,
            channel_key_id: item.channel_key_id,
            automatic: item.automatic,
            name: item.model_name,
            enabled: item.available,
            channel_id: item.channel_id,
            channel_name: item.channel_name,
            key_name: item.key_name,
            protocols: item.protocols,
            item_id: item.id,
        })),
        [group.items]
    );

    const onSuccess = useCallback(() => toast.success(t('toast.updated')), [t]);
    const onError = useCallback((error: Error) => toast.error(t('toast.updateFailed'), { description: error.message }), [t]);

    // 重排只修改顺序，显式保留排除项，避免把拖动期间新增的自动成员当成手动移除。
    const submitOrder = useCallback((next: SelectedMember[]) => {
        if (updateGroup.isPending) return;
        setPendingOrder(next);
        updateGroup.mutate(
            { id: group.id, items: next.map(memberInput), excluded_grant_ids: group.excluded_grant_ids },
            { onSuccess, onError, onSettled: () => setPendingOrder(undefined) },
        );
    }, [group.id, group.excluded_grant_ids, updateGroup, onSuccess, onError]);

    const handleRemoveMember = useCallback((id: string) => {
        const member = displayMembers.find((m) => m.id === id);
        if (!member?.item_id || updateGroup.isPending) return;
        updateGroup.mutate({ id: group.id, remove_item_id: member.item_id }, { onSuccess, onError });
    }, [displayMembers, group.id, updateGroup, onSuccess, onError]);

    const handleRemoveNode = useCallback((node: MemberNode) => {
        const itemIds = node.members.flatMap((member) => member.item_id ? [member.item_id] : []);
        if (!itemIds.length || updateGroup.isPending) return;
        updateGroup.mutate({ id: group.id, remove_item_ids: itemIds }, { onSuccess, onError });
    }, [group.id, updateGroup, onSuccess, onError]);

    // 手动选择锁定整个渠道模型池，再次点击该节点取消选择。
    const handleActivateNode = useCallback((node: MemberNode) => {
        if (group.mode !== 'manual' || activateItem.isPending) return;
        const active = getNodeRuntimeStats(node, group, now).isActive;
        const member = node.members.find((current) => getMemberRuntimeState(current, group, now).status === 'ok') ?? node.members[0];
        if (member.item_id === undefined) return;
        activateItem.mutate(
            { id: group.id, active_item_id: active ? 0 : member.item_id },
            { onSuccess, onError },
        );
    }, [activateItem, group, now, onError, onSuccess]);

    const handleSubmitEdit = useCallback((values: GroupCreateRequest, membersEdited: boolean, onDone: () => void) => {
        const payload: GroupUpdateRequest & { id: number } = { id: group.id };

        if (values.name !== group.name) payload.name = values.name;
        if (JSON.stringify(values.match_rules) !== JSON.stringify(group.match_rules)) payload.match_rules = values.match_rules;
        if (values.mode !== group.mode) payload.mode = values.mode;
        if (values.key_strategy !== group.key_strategy) payload.key_strategy = values.key_strategy;
        if (
            values.relay_config.member_max_attempts !== group.relay_config.member_max_attempts ||
            values.relay_config.member_retry_interval_seconds !== group.relay_config.member_retry_interval_seconds ||
            values.relay_config.member_non_stream_response_timeout_seconds !== group.relay_config.member_non_stream_response_timeout_seconds ||
            values.relay_config.member_stream_first_event_timeout_seconds !== group.relay_config.member_stream_first_event_timeout_seconds ||
            values.relay_config.member_cooldown_seconds !== group.relay_config.member_cooldown_seconds ||
            values.relay_config.member_affinity_seconds !== group.relay_config.member_affinity_seconds ||
            values.relay_config.key_cooldown_seconds !== group.relay_config.key_cooldown_seconds
        ) payload.relay_config = values.relay_config;
        // 仅改规则时由服务端同步，避免把预览中失配的自动项误记为人工排除。
        if (membersEdited) payload.items = values.items;
        if (membersEdited || JSON.stringify(values.excluded_grant_ids) !== JSON.stringify(group.excluded_grant_ids)) {
            payload.excluded_grant_ids = values.excluded_grant_ids;
        }

        if (Object.keys(payload).length === 1) {
            onDone();
            return;
        }

        updateGroup.mutate(payload, {
            onSuccess: () => {
                onSuccess();
                onDone();
            },
            onError,
        });
    }, [group, onSuccess, onError, updateGroup]);

    return (
        <article className="flex flex-col rounded-3xl border border-border bg-card text-card-foreground p-4">
            <header className="flex items-center justify-between mb-3 relative overflow-visible rounded-xl -mx-1 px-1 -my-1 py-1">
                <div className="relative flex-1 mr-2 min-w-0 group/title">
                    <Tooltip>
                        <TooltipTrigger asChild>
                            <h3 className="text-lg font-bold truncate">{group.name}</h3>
                        </TooltipTrigger>
                        <TooltipContent key={group.name} side="top" sideOffset={10} align="center">
                            {group.name}
                        </TooltipContent>
                    </Tooltip>
                </div>

                <div className="flex items-center gap-1 shrink-0">
                    <MorphingDialog>
                        {/* trigger 自身渲染 motion.div 承担弹窗形变, 故由它出元素, IconButton 只补样式。 */}
                        <IconButton asChild className="size-7">
                            <MorphingDialogTrigger aria-label={t('detail.actions.edit')} title={t('detail.actions.edit')}>
                                <Pencil className="size-4" />
                            </MorphingDialogTrigger>
                        </IconButton>

                        <MorphingDialogContainer>
                            <MorphingDialogContent
                                dismissOnClickOutside={false}
                                className="relative w-[min(calc(100vw-2rem),56rem)] h-[min(calc(100dvh-3rem),45rem)] bg-card text-card-foreground px-6 py-4 rounded-3xl flex flex-col overflow-hidden"
                            >
                                <EditDialogContent
                                    group={group}
                                    displayMembers={displayMembers}
                                    now={now}
                                    isSubmitting={updateGroup.isPending}
                                    onSubmit={handleSubmitEdit}
                                />
                            </MorphingDialogContent>
                        </MorphingDialogContainer>
                    </MorphingDialog>

                    {/* CopyIconButton 自带按钮元素与复制成功的图标切换, 故以 asChild 交给它渲染。 */}
                    <IconButton asChild className="size-7">
                        <CopyIconButton
                            text={group.name}
                            copyIconClassName="size-4"
                            checkIconClassName="size-4 text-primary"
                        />
                    </IconButton>
                    {/* asChild 保留 motion.button: 它与确认态共享 layoutId, 换成普通按钮会丢掉形变动画。 */}
                    {!confirmDelete && (
                        <IconButton asChild className="size-7 hover:text-destructive-text">
                            <motion.button
                                layoutId={`delete-btn-group-${group.id}`}
                                type="button"
                                aria-label={t('detail.actions.delete')}
                                title={t('detail.actions.delete')}
                                onClick={() => setConfirmDelete(true)}
                            >
                                <Trash2 className="size-4" />
                            </motion.button>
                        </IconButton>
                    )}
                </div>

                <AnimatePresence>
                    {confirmDelete && (
                        <motion.div layoutId={`delete-btn-group-${group.id}`} className="absolute inset-0 flex items-center justify-center gap-2 bg-destructive p-2 rounded-xl" transition={{ type: 'spring', stiffness: 400, damping: 30 }}>
                            <button
                                type="button"
                                aria-label={t('detail.actions.cancel')}
                                title={t('detail.actions.cancel')}
                                onClick={() => setConfirmDelete(false)}
                                className="flex h-7 w-7 items-center justify-center rounded-lg bg-destructive-foreground/20 text-destructive-foreground transition-all hover:bg-destructive-foreground/30 active:scale-95"
                            >
                                <X className="size-4" />
                            </button>
                            <button type="button" onClick={() => deleteGroup.mutate(group.id, { onSuccess: () => toast.success(t('toast.deleted')) })} disabled={deleteGroup.isPending} className="flex-1 h-7 flex items-center justify-center gap-2 rounded-lg bg-destructive-foreground text-destructive text-sm font-semibold transition-all hover:bg-destructive-foreground/90 active:scale-[0.98] disabled:opacity-50 disabled:cursor-not-allowed">
                                <Trash2 className="size-3.5" />
                                {t('detail.actions.confirmDelete')}
                            </button>
                        </motion.div>
                    )}
                </AnimatePresence>
            </header>

            <section className="flex flex-col rounded-xl border border-border/50 bg-muted/30 overflow-hidden relative h-101">
                <RouteModeBar mode={group.mode} keyStrategy={group.key_strategy} />
                <div className="flex-1 min-h-0">
                    <MemberList
                        members={pendingOrder ?? displayMembers}
                        onReorder={submitOrder}
                        onRemove={handleRemoveMember}
                        onRemoveNode={handleRemoveNode}
                        onActivateNode={group.mode === 'manual' ? handleActivateNode : undefined}
                        group={group}
                        now={now}
                        autoScrollOnAdd={false}
                        layoutScope={`card-${group.id}`}
                    />
                </div>
            </section>
        </article >
    );
});
