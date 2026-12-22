import { memo, useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';
import { Pencil, Trash2, ArrowDownToLine, ArrowUpFromLine } from 'lucide-react';
import { motion, AnimatePresence } from 'motion/react';
import { useTranslations } from 'use-intl';
import { useUpdateModel, useDeleteModel, type LLMInfo } from '@/api/model';
import { getModelIcon } from '@/lib/model-icons';
import { toast } from 'sonner';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { ModelDeleteOverlay, ModelEditOverlay } from './ItemOverlays';
import { cn } from '@/lib/utils';
import { createPortal } from 'react-dom';

interface ModelItemProps {
    model: LLMInfo;
    layout?: 'grid' | 'list';
}

// 缓存编辑弹层实测高度，首次打开即可正确判断是否需要向上弹出
let cachedEditOverlayHeight = 0;

export const ModelItem = memo(function ModelItem({ model, layout = 'grid' }: ModelItemProps) {
    const t = useTranslations('model');
    const isListLayout = layout === 'list';
    const [isEditOpen, setIsEditOpen] = useState(false);
    const [confirmDelete, setConfirmDelete] = useState(false);
    const [overlayRect, setOverlayRect] = useState<{ top: number; left: number; width: number } | null>(null);
    const instanceId = useId();
    const editLayoutId = `edit-btn-${model.name}-${instanceId}`;
    const deleteLayoutId = `delete-btn-${model.name}-${instanceId}`;
    const cardRef = useRef<HTMLElement | null>(null);
    const editButtonRef = useRef<HTMLButtonElement | null>(null);
    const [editValues, setEditValues] = useState(() => ({
        input: model.input.toString(),
        output: model.output.toString(),
        cache_read: model.cache_read.toString(),
        cache_write: model.cache_write.toString(),
    }));

    const updateModel = useUpdateModel();
    const deleteModel = useDeleteModel();

    const { Icon, className: iconClassName } = useMemo(() => getModelIcon(model.name), [model.name]);

    const updateOverlayRect = useCallback(() => {
        const card = cardRef.current;
        if (!card) return;
        const rect = card.getBoundingClientRect();
        const height = cachedEditOverlayHeight || 220;
        const margin = 8;
        const flipUp = rect.top + height + margin > window.innerHeight;
        const rawTop = flipUp ? rect.bottom - height : rect.top;
        const top = Math.min(Math.max(rawTop, margin), Math.max(margin, window.innerHeight - height - margin));
        const width = Math.min(rect.width, window.innerWidth - margin * 2);
        const left = Math.min(Math.max(rect.left, margin), Math.max(margin, window.innerWidth - width - margin));
        setOverlayRect((prev) => {
            if (prev && prev.top === top && prev.left === left && prev.width === width) {
                return prev;
            }
            return { top, left, width };
        });
    }, []);

    const closeEdit = useCallback(() => {
        setIsEditOpen(false);
        window.requestAnimationFrame(() => editButtonRef.current?.focus());
    }, []);

    const handleOverlayHeightChange = useCallback((height: number) => {
        if (height === cachedEditOverlayHeight) return;
        cachedEditOverlayHeight = height;
        updateOverlayRect();
    }, [updateOverlayRect]);

    const handleEditClick = () => {
        setConfirmDelete(false);
        setEditValues({
            input: model.input.toString(),
            output: model.output.toString(),
            cache_read: model.cache_read.toString(),
            cache_write: model.cache_write.toString(),
        });
        // Ensure first open already has anchor geometry so layout animation can run.
        updateOverlayRect();
        setIsEditOpen(true);
    };

    const handleCancelEdit = () => {
        closeEdit();
    };

    const handleSaveEdit = () => {
        updateModel.mutate({
            name: model.name,
            input: parseFloat(editValues.input) || 0,
            output: parseFloat(editValues.output) || 0,
            cache_read: parseFloat(editValues.cache_read) || 0,
            cache_write: parseFloat(editValues.cache_write) || 0,
        }, {
            onSuccess: () => {
                closeEdit();
                toast.success(t('toast.updated'));
            },
            onError: (error) => {
                toast.error(t('toast.updateFailed'), { description: error.message });
            }
        });
    };

    const handleDeleteClick = () => {
        if (isEditOpen) closeEdit();
        setConfirmDelete(true);
    };
    const handleCancelDelete = () => setConfirmDelete(false);
    const handleConfirmDelete = () => {
        deleteModel.mutate(model.name, {
            onSuccess: () => {
                setConfirmDelete(false);
                toast.success(t('toast.deleted'));
            },
            onError: (error) => {
                setConfirmDelete(false);
                toast.error(t('toast.deleteFailed'), { description: error.message });
            }
        });
    };

    useEffect(() => {
        if (!confirmDelete) return;
        const handleKeyDown = (event: KeyboardEvent) => {
            if (event.key === 'Escape') setConfirmDelete(false);
        };
        document.addEventListener('keydown', handleKeyDown);
        return () => document.removeEventListener('keydown', handleKeyDown);
    }, [confirmDelete]);

    useEffect(() => {
        if (!isEditOpen) return;

        const handleKeyDown = (event: KeyboardEvent) => {
            if (event.key === 'Escape') {
                event.preventDefault();
                closeEdit();
            }
        };

        updateOverlayRect();
        window.addEventListener('resize', updateOverlayRect);
        window.addEventListener('scroll', updateOverlayRect, true);
        document.addEventListener('keydown', handleKeyDown);

        return () => {
            window.removeEventListener('resize', updateOverlayRect);
            window.removeEventListener('scroll', updateOverlayRect, true);
            document.removeEventListener('keydown', handleKeyDown);
        };
    }, [isEditOpen, updateOverlayRect, closeEdit]);

    const shouldRenderEditPortal = isEditOpen || overlayRect !== null;

    return (
        <article
            ref={cardRef}
            className={cn(
                'group relative rounded-3xl border border-border bg-card flex items-center gap-3 p-4',
                (isEditOpen || confirmDelete) && 'z-50'
            )}
        >
            <Icon aria-hidden="true" className={iconClassName} width={52} height={52} />

            <div className="flex-1 min-w-0 flex flex-col justify-center gap-2">
                <Tooltip>
                    <TooltipTrigger asChild>
                        <span className="w-fit max-w-full text-base font-semibold text-card-foreground leading-tight truncate">
                            {model.name}
                        </span>
                    </TooltipTrigger>
                    <TooltipContent key={model.name} side="top" sideOffset={10} align="center">
                        {model.name}
                    </TooltipContent>
                </Tooltip>

                {isListLayout ? (
                    <p className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-sm text-muted-foreground">
                        <span className="inline-flex items-center gap-1 whitespace-nowrap">
                            <ArrowDownToLine className="size-3.5 shrink-0 text-primary" />
                            {t('card.inputCache')}
                            <span className="tabular-nums">{model.input.toFixed(2)}/{model.cache_read.toFixed(2)}$</span>
                        </span>
                        <span className="hidden text-muted-foreground/60 sm:inline">|</span>
                        <span className="inline-flex items-center gap-1 whitespace-nowrap">
                            <ArrowUpFromLine className="size-3.5 shrink-0 text-primary" />
                            {t('card.outputCache')}
                            <span className="tabular-nums">{model.output.toFixed(2)}/{model.cache_write.toFixed(2)}$</span>
                        </span>
                    </p>
                ) : (
                    <>
                        <p className="flex items-center gap-1.5 text-sm text-muted-foreground">
                            <ArrowDownToLine className="size-3.5 shrink-0 text-primary" />
                            <span className="truncate">{t('card.inputCache')}</span>
                            <span className="shrink-0 tabular-nums">{model.input.toFixed(2)}/{model.cache_read.toFixed(2)}$</span>
                        </p>

                        <p className="flex items-center gap-1.5 text-sm text-muted-foreground">
                            <ArrowUpFromLine className="size-3.5 shrink-0 text-primary" />
                            <span className="truncate">{t('card.outputCache')}</span>
                            <span className="shrink-0 tabular-nums">{model.output.toFixed(2)}/{model.cache_write.toFixed(2)}$</span>
                        </p>
                    </>
                )}
            </div>

            <div
                className={cn(
                    isListLayout
                        ? 'shrink-0 flex items-center gap-2 self-center'
                        : 'shrink-0 flex flex-col justify-between self-stretch',
                    (isEditOpen || confirmDelete) && 'invisible pointer-events-none'
                )}
            >
                <motion.button
                    ref={editButtonRef}
                    layoutId={editLayoutId}
                    type="button"
                    aria-label={t('card.edit')}
                    title={t('card.edit')}
                    onClick={handleEditClick}
                    disabled={isEditOpen || confirmDelete}
                    className="h-9 w-9 flex items-center justify-center rounded-lg bg-muted/60 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:opacity-50"
                >
                    <Pencil className="size-4" />
                </motion.button>

                <motion.button
                    layoutId={deleteLayoutId}
                    type="button"
                    aria-label={t('card.delete')}
                    title={t('card.delete')}
                    onClick={handleDeleteClick}
                    disabled={isEditOpen || confirmDelete}
                    className="h-9 w-9 flex items-center justify-center rounded-lg bg-destructive/10 text-destructive-text transition-colors hover:bg-destructive hover:text-destructive-foreground disabled:opacity-50"
                >
                    <Trash2 className="size-4" />
                </motion.button>
            </div>

            <AnimatePresence>
                {confirmDelete && (
                    <ModelDeleteOverlay
                        layoutId={deleteLayoutId}
                        isPending={deleteModel.isPending}
                        onCancel={handleCancelDelete}
                        onConfirm={handleConfirmDelete}
                    />
                )}
            </AnimatePresence>

            {shouldRenderEditPortal && typeof document !== 'undefined'
                ? createPortal(
                    <AnimatePresence onExitComplete={() => setOverlayRect(null)}>
                        {isEditOpen && overlayRect && (
                            <>
                                <motion.div
                                    key={`${editLayoutId}-backdrop`}
                                    initial={{ opacity: 0 }}
                                    animate={{ opacity: 1 }}
                                    exit={{ opacity: 0 }}
                                    onClick={() => { if (!updateModel.isPending) closeEdit(); }}
                                    className="fixed inset-0 z-[85] bg-black/20 backdrop-blur-[1px]"
                                />
                                <div
                                    key={`${editLayoutId}-panel`}
                                    className="fixed z-[90]"
                                    style={{
                                        top: `${overlayRect.top}px`,
                                        left: `${overlayRect.left}px`,
                                        width: `${overlayRect.width}px`,
                                    }}
                                >
                                    <ModelEditOverlay
                                        layoutId={editLayoutId}
                                        onHeightChange={handleOverlayHeightChange}
                                        modelName={model.name}
                                        editValues={editValues}
                                        isPending={updateModel.isPending}
                                        onChange={setEditValues}
                                        onCancel={handleCancelEdit}
                                        onSave={handleSaveEdit}
                                    />
                                </div>
                            </>
                        )}
                    </AnimatePresence>,
                    document.body
                )
                : null}
        </article>
    );
});
