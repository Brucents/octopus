import { useEffect, useRef } from 'react';
import { Check, Loader, Trash2, X } from 'lucide-react';
import { motion } from 'motion/react';
import { useTranslations } from 'use-intl';
import { Input } from '@/components/ui/input';

type EditValues = {
    input: string;
    output: string;
    cache_read: string;
    cache_write: string;
};

type ModelDeleteOverlayProps = {
    layoutId: string;
    isPending: boolean;
    onCancel: () => void;
    onConfirm: () => void;
};

export function ModelDeleteOverlay({
    layoutId,
    isPending,
    onCancel,
    onConfirm,
}: ModelDeleteOverlayProps) {
    const t = useTranslations('model.overlay');
    return (
        <motion.div
            layoutId={layoutId}
            className="absolute inset-0 flex items-center justify-center gap-3 bg-destructive p-4 rounded-3xl"
            transition={{ type: 'spring', stiffness: 400, damping: 30 }}
        >
            <button
                type="button"
                onClick={onCancel}
                className="h-9 px-4 whitespace-nowrap flex items-center justify-center gap-1.5 rounded-xl bg-destructive-foreground/20 text-destructive-foreground text-sm font-medium transition-all hover:bg-destructive-foreground/30 active:scale-[0.98]"
            >
                <X className="size-4 shrink-0" />
                {t('cancel')}
            </button>
            <button
                type="button"
                onClick={onConfirm}
                disabled={isPending}
                className="h-9 px-4 whitespace-nowrap flex items-center justify-center gap-1.5 rounded-xl bg-destructive-foreground text-destructive text-sm font-medium transition-all hover:bg-destructive-foreground/90 active:scale-[0.98] disabled:opacity-50 disabled:cursor-not-allowed"
            >
                {isPending ? (
                    <Loader className="size-4 shrink-0 animate-spin" />
                ) : (
                    <Trash2 className="size-4 shrink-0" />
                )}
                {isPending ? t('deleting') : t('confirmDelete')}
            </button>
        </motion.div>
    );
}

type ModelEditOverlayProps = {
    layoutId: string;
    onHeightChange?: (height: number) => void;
    modelName: string;
    editValues: EditValues;
    isPending: boolean;
    onChange: (next: EditValues) => void;
    onCancel: () => void;
    onSave: () => void;
};

export function ModelEditOverlay({
    layoutId,
    onHeightChange,
    modelName,
    editValues,
    isPending,
    onChange,
    onCancel,
    onSave,
}: ModelEditOverlayProps) {
    const t = useTranslations('model.overlay');
    const formRef = useRef<HTMLFormElement | null>(null);

    useEffect(() => {
        const form = formRef.current;
        if (!form) return;

        const getFocusables = () =>
            Array.from(
                form.querySelectorAll<HTMLElement>(
                    'input:not([disabled]):not([type="hidden"]), button:not([disabled]), [tabindex]:not([tabindex="-1"])'
                )
            );

        if (!form.contains(document.activeElement)) {
            const elements = getFocusables();
            (elements[0] ?? form).focus();
        }

        const handleKeyDown = (event: KeyboardEvent) => {
            if (event.key !== 'Tab') return;
            const elements = getFocusables();
            if (elements.length === 0) {
                event.preventDefault();
                form.focus();
                return;
            }
            const first = elements[0]!;
            const last = elements[elements.length - 1]!;
            const current = document.activeElement as HTMLElement | null;
            if (!current || !form.contains(current)) {
                event.preventDefault();
                (event.shiftKey ? last : first).focus();
            } else if (event.shiftKey && current === first) {
                event.preventDefault();
                last.focus();
            } else if (!event.shiftKey && current === last) {
                event.preventDefault();
                first.focus();
            }
        };

        document.addEventListener('keydown', handleKeyDown);
        return () => document.removeEventListener('keydown', handleKeyDown);
    }, []);

    return (
        <motion.form
            role="dialog"
            aria-modal="true"
            aria-label={modelName}
            tabIndex={-1}
            layoutId={layoutId}
            ref={(node) => {
                formRef.current = node;
                if (node && onHeightChange) {
                    onHeightChange(node.offsetHeight);
                }
            }}
            onSubmit={(event) => {
                event.preventDefault();
                if (!isPending) onSave();
            }}
            className="flex flex-col bg-card p-5 rounded-3xl border border-border shadow-xl outline-none"
            transition={{ type: 'spring', stiffness: 400, damping: 30 }}
        >
            <h3 className="text-sm font-semibold text-card-foreground line-clamp-1 mb-3">
                {modelName}
            </h3>

            <div className="grid grid-cols-2 gap-2">
                <label className="grid gap-1 text-xs text-muted-foreground">
                    {t('input')}
                    <Input
                        autoFocus
                        type="number"
                        step="any"
                        value={editValues.input}
                        onChange={(e) => onChange({ ...editValues, input: e.target.value })}
                        className="h-9 text-sm rounded-xl"
                    />
                </label>
                <label className="grid gap-1 text-xs text-muted-foreground">
                    {t('output')}
                    <Input
                        type="number"
                        step="any"
                        value={editValues.output}
                        onChange={(e) => onChange({ ...editValues, output: e.target.value })}
                        className="h-9 text-sm rounded-xl"
                    />
                </label>
                <label className="grid gap-1 text-xs text-muted-foreground">
                    {t('cacheRead')}
                    <Input
                        type="number"
                        step="any"
                        value={editValues.cache_read}
                        onChange={(e) => onChange({ ...editValues, cache_read: e.target.value })}
                        className="h-9 text-sm rounded-xl"
                    />
                </label>
                <label className="grid gap-1 text-xs text-muted-foreground">
                    {t('cacheWrite')}
                    <Input
                        type="number"
                        step="any"
                        value={editValues.cache_write}
                        onChange={(e) => onChange({ ...editValues, cache_write: e.target.value })}
                        className="h-9 text-sm rounded-xl"
                    />
                </label>
            </div>

            <div className="flex gap-2 pt-2 mt-3">
                <button
                    type="button"
                    onClick={onCancel}
                    disabled={isPending}
                    className="flex-1 h-9 whitespace-nowrap flex items-center justify-center gap-1.5 rounded-xl bg-muted text-muted-foreground text-sm font-medium transition-all hover:bg-muted/80 active:scale-[0.98] disabled:opacity-50"
                >
                    <X className="size-4 shrink-0" />
                    {t('cancel')}
                </button>
                <button
                    type="submit"
                    disabled={isPending}
                    className="flex-1 h-9 whitespace-nowrap flex items-center justify-center gap-1.5 rounded-xl bg-primary text-primary-foreground text-sm font-medium transition-all hover:bg-primary/90 active:scale-[0.98] disabled:opacity-50"
                >
                    {isPending ? <Loader className="size-4 shrink-0 animate-spin" /> : <Check className="size-4 shrink-0" />}
                    {t('save')}
                </button>
            </div>
        </motion.form>
    );
}
