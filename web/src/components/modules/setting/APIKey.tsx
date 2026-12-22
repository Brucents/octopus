import { useId, useState } from 'react';
import { useTranslations } from 'use-intl';
import { KeyRound, Plus, Loader, Trash2, Check, X, Info, CalendarDays, Pencil, Maximize2 } from 'lucide-react';
import { motion, AnimatePresence } from 'motion/react';
import { Input } from '@/components/ui/input';
import { Calendar } from '@/components/ui/calendar';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
import { Switch } from '@/components/ui/switch';
import { Badge } from '@/components/ui/badge';
import {
    MorphingDialog,
    MorphingDialogContainer,
    MorphingDialogContent,
    MorphingDialogTitle,
    MorphingDialogTrigger,
    useMorphingDialog,
} from '@/components/ui/morphing-dialog';
import {
    useAPIKeyList,
    useCreateAPIKey,
    useUpdateAPIKey,
    useDeleteAPIKey,
    type APIKey,
} from '@/api/apikey';
import { useGroupList } from '@/api/group';
import { useStatsAPIKey } from '@/api/stats';
import { cn } from '@/lib/utils';
import { toast } from 'sonner';
import { CopyIconButton } from '@/components/common/CopyButton';

// 统一按浏览器本地时区合成 Unix 秒时间戳，与后端校验及 APIKeyDashboard 展示口径一致。
function toLocalExpireAt(date: Date, time: string): number {
    const normalized = normalizeHHmm(time);
    const [hh, mm] = normalized.split(':').map(Number);
    const localDate = new Date(date.getFullYear(), date.getMonth(), date.getDate(), hh, mm, 0, 0);
    return Math.floor(localDate.getTime() / 1000);
}

function parseExpireDate(expireAt?: number): Date | undefined {
    if (!expireAt) return undefined;
    const d = new Date(expireAt * 1000);
    return Number.isNaN(d.getTime()) ? undefined : d;
}

function formatLocalHHmm(date?: Date): string {
    if (!date) return '00:00';
    return `${date.getHours().toString().padStart(2, '0')}:${date.getMinutes().toString().padStart(2, '0')}`;
}

function normalizeHHmm(input: string): string {
    const cleaned = input.replace(/[^\d:]/g, '');
    const parts = cleaned.includes(':') ? cleaned.split(':') : [cleaned.slice(0, 2), cleaned.slice(2, 4)];
    const hh = Math.min(23, Math.max(0, parseInt(parts[0] || '0', 10)));
    const mm = Math.min(59, Math.max(0, parseInt(parts[1] || '0', 10)));
    return `${hh.toString().padStart(2, '0')}:${mm.toString().padStart(2, '0')}`;
}

function normalizeMoneyInput(input: string): string {
    const cleaned = input.replace(/[^\d.]/g, '');
    const [intPart, ...rest] = cleaned.split('.');
    return rest.length > 0 ? `${intPart}.${rest.join('').slice(0, 6)}` : intPart;
}

type APIKeyFormData = Omit<APIKey, 'id'>;

interface APIKeyFormProps {
    title: string;
    apiKey?: APIKey;
    isPending: boolean;
    submitLabel: string;
    onSubmit: (data: APIKeyFormData) => void;
    onClose: () => void;
}

function APIKeyForm({ title, apiKey, isPending, submitLabel, onSubmit, onClose }: APIKeyFormProps) {
    const t = useTranslations('setting');
    const { data: groups = [] } = useGroupList();

    const [form, setForm] = useState<APIKeyFormData>(() => ({
        name: apiKey?.name ?? '',
        api_key: apiKey?.api_key ?? '',
        enabled: apiKey?.enabled ?? true,
        expire_at: apiKey?.expire_at,
        max_cost: apiKey?.max_cost,
        supported_models: apiKey?.supported_models ?? [],
    }));
    const [maxCostInput, setMaxCostInput] = useState(() =>
        apiKey?.max_cost != null ? String(apiKey.max_cost) : ''
    );
    const [expireDateDraft, setExpireDateDraft] = useState<Date | undefined>(() =>
        parseExpireDate(apiKey?.expire_at)
    );
    const [expireTimeDraft, setExpireTimeDraft] = useState<string>(() =>
        formatLocalHHmm(parseExpireDate(apiKey?.expire_at))
    );
    const [expireEdited, setExpireEdited] = useState(false);
    const [expireOpen, setExpireOpen] = useState(false);

    const availableModels = Array.from(new Set(groups.map((g) => g.name).filter(Boolean)));
    const supportedModels = new Set(form.supported_models);

    const neverExpire = !expireDateDraft;
    const isUnlimitedCost = maxCostInput.trim() === '';

    const expireLabel = neverExpire
        ? t('apiKey.form.neverExpire')
        : expireDateDraft.toLocaleDateString();

    const updateForm = (updater: Partial<APIKeyFormData>) => {
        setForm((prev) => ({ ...prev, ...updater }));
    };

    const handleSelectDate = (d: Date | undefined) => {
        setExpireEdited(true);
        setExpireDateDraft(d);
        if (d) {
            setExpireOpen(false);
        }
    };

    const handleTimeBlur = () => {
        if (!expireDateDraft) return;
        const normalized = normalizeHHmm(expireTimeDraft);
        if (normalized !== expireTimeDraft) {
            setExpireTimeDraft(normalized);
            setExpireEdited(true);
        }
    };

    const handleToggleNeverExpire = () => {
        setExpireEdited(true);
        if (neverExpire) {
            setExpireDateDraft(new Date());
        } else {
            setExpireDateDraft(undefined);
            setExpireOpen(false);
        }
    };

    const handleMaxCostChange = (val: string) => {
        const normalized = normalizeMoneyInput(val);
        setMaxCostInput(normalized);
        const num = parseFloat(normalized);
        updateForm({ max_cost: Number.isFinite(num) ? num : undefined });
    };

    const handleClearMaxCost = () => {
        setMaxCostInput('');
        updateForm({ max_cost: undefined });
    };

    const handleSubmit = (e: React.FormEvent) => {
        e.preventDefault();
        if (!form.name.trim()) return;
        // 未修改过期时间时保留原时间戳，避免无意重算或丢失秒数；修改过则在提交时用同一合成函数计算，避免回车绕过 onBlur。
        const resolvedExpireAt = expireEdited
            ? (expireDateDraft ? toLocalExpireAt(expireDateDraft, expireTimeDraft) : undefined)
            : apiKey?.expire_at;
        onSubmit({
            ...form,
            expire_at: resolvedExpireAt,
        });
    };

    return (
        <form onSubmit={handleSubmit} className="grid gap-2.5">
            <MorphingDialogTitle className="text-base font-semibold text-card-foreground">
                {title}
            </MorphingDialogTitle>

            <label className="grid gap-1 text-xs text-muted-foreground">
                {t('apiKey.form.name')}
                <Input
                    autoFocus
                    type="text"
                    value={form.name}
                    onChange={(e) => updateForm({ name: e.target.value })}
                    className="h-9 text-sm rounded-xl"
                    disabled={isPending}
                    required
                />
            </label>

            <label className="grid gap-1 text-xs text-muted-foreground">
                {t('apiKey.form.value')}
                <Input
                    type="text"
                    value={form.api_key}
                    onChange={(e) => updateForm({ api_key: e.target.value })}
                    placeholder={t('apiKey.form.valuePlaceholder')}
                    className="h-9 text-sm rounded-xl"
                    disabled={isPending}
                />
            </label>

            <div className="grid gap-1 text-xs text-muted-foreground">
                {t('apiKey.form.maxCost')}
                <div className="flex items-center gap-2">
                    <div className="relative flex-1 min-w-0">
                        <span className="absolute left-3 top-1/2 -translate-y-1/2 text-sm text-muted-foreground">$</span>
                        <Input
                            type="text"
                            inputMode="decimal"
                            placeholder={t('apiKey.form.maxCostPlaceholder')}
                            value={maxCostInput}
                            onChange={(e) => handleMaxCostChange(e.target.value)}
                            className="h-9 text-sm rounded-xl pl-7"
                            disabled={isPending}
                        />
                    </div>
                    <button
                        type="button"
                        onClick={handleClearMaxCost}
                        disabled={isPending}
                        aria-pressed={isUnlimitedCost}
                        className={cn(
                            'h-9 px-3 rounded-xl border text-sm transition-colors shrink-0',
                            isUnlimitedCost
                                ? 'bg-primary text-primary-foreground border-primary/30'
                                : 'border-border bg-muted/20 text-foreground hover:bg-muted/30',
                            isPending && 'opacity-50 cursor-not-allowed'
                        )}
                    >
                        {t('apiKey.form.unlimited')}
                    </button>
                </div>
            </div>

            <div className="grid gap-1 text-xs text-muted-foreground">
                {t('apiKey.form.expireAt')}
                <div className="flex flex-wrap items-center gap-2 relative">
                    <Popover
                        open={expireOpen && !neverExpire}
                        onOpenChange={setExpireOpen}
                    >
                        <PopoverTrigger asChild>
                            <button
                                type="button"
                                disabled={isPending || neverExpire}
                                className="h-9 min-w-32 flex-1 flex items-center justify-between gap-2 rounded-xl border border-border bg-muted/20 px-3 text-sm text-foreground transition-colors hover:bg-muted/30 disabled:opacity-50"
                            >
                                <span className="truncate">{expireLabel}</span>
                                <CalendarDays className="size-4 shrink-0 text-muted-foreground" />
                            </button>
                        </PopoverTrigger>
                        <PopoverContent
                            align="start"
                            side="bottom"
                            sideOffset={8}
                            className="w-fit rounded-2xl border border-border/60 shadow-xl overflow-hidden bg-card p-0"
                        >
                            <Calendar
                                mode="single"
                                selected={expireDateDraft}
                                onSelect={handleSelectDate}
                                disabled={isPending}
                                classNames={{ today: '' }}
                            />
                        </PopoverContent>
                    </Popover>

                    <Input
                        type="text"
                        value={expireTimeDraft}
                        onChange={(e) => {
                            setExpireEdited(true);
                            setExpireTimeDraft(e.target.value.replace(/[^\d:]/g, '').slice(0, 5));
                        }}
                        onBlur={handleTimeBlur}
                        className="h-9 w-[88px] shrink-0 text-sm tabular-nums rounded-xl"
                        disabled={isPending || neverExpire}
                        inputMode="numeric"
                        placeholder="HH:mm"
                    />

                    <button
                        type="button"
                        onClick={handleToggleNeverExpire}
                        disabled={isPending}
                        aria-pressed={neverExpire}
                        className={cn(
                            'h-9 px-3 rounded-xl border text-sm transition-colors whitespace-nowrap shrink-0',
                            neverExpire
                                ? 'bg-primary text-primary-foreground border-primary/30'
                                : 'border-border bg-muted/20 text-foreground hover:bg-muted/30',
                            isPending && 'opacity-50 cursor-not-allowed'
                        )}
                    >
                        {t('apiKey.form.neverExpire')}
                    </button>
                </div>
            </div>

            <div className="grid gap-1">
                <div className="text-xs text-muted-foreground">{t('apiKey.form.supportedModels')}</div>
                <div className="max-h-40 overflow-auto rounded-xl p-2">
                    {availableModels.length === 0 ? (
                        <div className="text-xs text-muted-foreground py-2 text-center">
                            {t('apiKey.form.noModels')}
                        </div>
                    ) : (
                        <div className="flex flex-wrap gap-2">
                            {availableModels.map((m) => {
                                const checked = supportedModels.has(m);
                                return (
                                    <button
                                        key={m}
                                        type="button"
                                        disabled={isPending}
                                        onClick={() => updateForm({
                                            supported_models: checked
                                                ? form.supported_models.filter((name) => name !== m)
                                                : [...form.supported_models, m],
                                        })}
                                        className="text-left disabled:opacity-50"
                                    >
                                        <Badge
                                            variant={checked ? 'default' : 'outline'}
                                            className={cn(
                                                'cursor-pointer select-none',
                                                !checked && 'bg-background/40 hover:bg-background/70'
                                            )}
                                        >
                                            {m}
                                        </Badge>
                                    </button>
                                );
                            })}
                        </div>
                    )}
                </div>
            </div>

            <div className="flex items-center justify-between py-1">
                <span className="text-xs text-muted-foreground">{t('apiKey.form.enabled')}</span>
                <Switch
                    checked={form.enabled}
                    onCheckedChange={(checked) => updateForm({ enabled: checked })}
                    disabled={isPending}
                    aria-label={t('apiKey.form.enabled')}
                />
            </div>

            <div className="flex gap-2 pt-1">
                <button
                    type="button"
                    onClick={onClose}
                    disabled={isPending}
                    className="flex-1 h-9 flex items-center justify-center gap-1.5 rounded-xl bg-muted text-muted-foreground text-sm font-medium transition-all hover:bg-muted/80 active:scale-[0.98] disabled:opacity-50"
                >
                    <X className="size-4" />
                    {t('apiKey.form.cancel')}
                </button>
                <button
                    type="submit"
                    disabled={isPending || !form.name.trim()}
                    className="flex-1 h-9 flex items-center justify-center gap-1.5 rounded-xl bg-primary text-primary-foreground text-sm font-medium transition-all hover:bg-primary/90 active:scale-[0.98] disabled:opacity-50"
                >
                    {isPending ? <Loader className="size-4 animate-spin" /> : <Check className="size-4" />}
                    {submitLabel}
                </button>
            </div>
        </form>
    );
}

function APIKeyFormDialogBody({
    title,
    apiKey,
    isPending,
    submitLabel,
    onSubmit,
}: {
    title: string;
    apiKey?: APIKey;
    isPending: boolean;
    submitLabel: string;
    onSubmit: (data: APIKeyFormData, close: () => void) => void;
}) {
    const { setIsOpen } = useMorphingDialog();
    const close = () => setIsOpen(false);
    return (
        <APIKeyForm
            title={title}
            apiKey={apiKey}
            isPending={isPending}
            submitLabel={submitLabel}
            onSubmit={(data) => onSubmit(data, close)}
            onClose={close}
        />
    );
}

function APIKeyStatsDialogBody({ apiKey }: { apiKey: APIKey }) {
    const t = useTranslations('setting');
    const tCommon = useTranslations('common');
    const { setIsOpen } = useMorphingDialog();
    const { data: statsList = [] } = useStatsAPIKey();
    const stats = statsList.find((s) => s.api_key_id === apiKey.id);

    return (
        <div className="flex flex-col">
            <div className="flex items-center justify-between gap-2 mb-3">
                <MorphingDialogTitle className="text-sm font-semibold text-card-foreground line-clamp-1">
                    {apiKey.name}
                </MorphingDialogTitle>
                <button
                    type="button"
                    aria-label={tCommon('close')}
                    onClick={() => setIsOpen(false)}
                    className="size-8 shrink-0 flex items-center justify-center rounded-lg bg-muted text-muted-foreground transition-colors hover:bg-muted/80 hover:text-foreground"
                >
                    <X className="size-4" />
                </button>
            </div>

            {!stats ? (
                <div className="text-sm text-muted-foreground">{t('apiKey.stats.noData')}</div>
            ) : (
                <div className="grid grid-cols-2 gap-3 text-sm">
                    <div className="rounded-lg bg-muted/40 p-3">
                        <div className="text-xs text-muted-foreground">{t('apiKey.stats.inputToken')}</div>
                        <div className="font-medium tabular-nums">
                            {stats.input_token.formatted.value}
                            {stats.input_token.formatted.unit}
                        </div>
                    </div>
                    <div className="rounded-lg bg-muted/40 p-3">
                        <div className="text-xs text-muted-foreground">{t('apiKey.stats.outputToken')}</div>
                        <div className="font-medium tabular-nums">
                            {stats.output_token.formatted.value}
                            {stats.output_token.formatted.unit}
                        </div>
                    </div>
                    <div className="rounded-lg bg-muted/40 p-3">
                        <div className="text-xs text-muted-foreground">{t('apiKey.stats.inputCost')}</div>
                        <div className="font-medium tabular-nums">
                            {stats.input_cost.formatted.value}
                            {stats.input_cost.formatted.unit}
                        </div>
                    </div>
                    <div className="rounded-lg bg-muted/40 p-3">
                        <div className="text-xs text-muted-foreground">{t('apiKey.stats.outputCost')}</div>
                        <div className="font-medium tabular-nums">
                            {stats.output_cost.formatted.value}
                            {stats.output_cost.formatted.unit}
                        </div>
                    </div>
                    <div className="rounded-lg bg-muted/40 p-3">
                        <div className="text-xs text-muted-foreground">{t('apiKey.stats.requestSuccess')}</div>
                        <div className="font-medium tabular-nums">
                            {stats.request_success.formatted.value}
                            {stats.request_success.formatted.unit}
                        </div>
                    </div>
                    <div className="rounded-lg bg-muted/40 p-3">
                        <div className="text-xs text-muted-foreground">{t('apiKey.stats.requestFailed')}</div>
                        <div className="font-medium tabular-nums">
                            {stats.request_failed.formatted.value}
                            {stats.request_failed.formatted.unit}
                        </div>
                    </div>
                </div>
            )}
        </div>
    );
}

function APIKeyKeyItem({
    apiKey,
    deleteLayoutId,
    isUpdating,
    onUpdate,
    onDelete,
    isDeleting,
    now,
}: {
    apiKey: APIKey;
    deleteLayoutId: string;
    isUpdating: boolean;
    onUpdate: (data: APIKeyFormData, close: () => void) => void;
    onDelete: () => void;
    isDeleting: boolean;
    now: number;
}) {
    const t = useTranslations('setting');
    const tCommon = useTranslations('common');
    const tDashboard = useTranslations('apiKeyDashboard');
    const tChannel = useTranslations('channel.stats');
    const [confirmDelete, setConfirmDelete] = useState(false);
    const isExpired = Boolean(apiKey.expire_at && apiKey.expire_at * 1000 < now);

    return (
        <motion.div
            layout
            exit={{ opacity: 0, scale: 0.95, transition: { duration: 0.2 } }}
            transition={{ type: 'spring', stiffness: 500, damping: 30 }}
            className="group relative flex items-center justify-between gap-2 p-3 rounded-xl bg-muted/50 overflow-hidden origin-top"
        >
            <div className={cn('flex min-w-0 flex-1 items-center gap-1.5', !apiKey.enabled && 'opacity-60')}>
                <span className="text-sm font-medium truncate" title={apiKey.name}>{apiKey.name}</span>
                {!apiKey.enabled && (
                    <Badge variant="outline" className="shrink-0 px-1.5 py-0 text-[10px] text-muted-foreground">
                        {tChannel('keyDisabled')}
                    </Badge>
                )}
                {isExpired && (
                    <Badge variant="outline" className="shrink-0 border-destructive/30 bg-destructive/10 px-1.5 py-0 text-[10px] text-destructive-text">
                        {tDashboard('expired')}
                    </Badge>
                )}
            </div>

            <div className="flex shrink-0 items-center gap-1.5">
                <MorphingDialog>
                    <MorphingDialogTrigger
                        aria-label={apiKey.name}
                        title={apiKey.name}
                        className="flex size-8 items-center justify-center rounded-lg bg-muted/60 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground active:scale-95"
                    >
                        <Info className="size-4" />
                    </MorphingDialogTrigger>
                    <MorphingDialogContainer>
                        <MorphingDialogContent className="w-[min(340px,calc(100vw-2rem))] max-h-[80dvh] overflow-auto rounded-3xl border border-border bg-card p-5 text-card-foreground shadow-xl">
                            <APIKeyStatsDialogBody apiKey={apiKey} />
                        </MorphingDialogContent>
                    </MorphingDialogContainer>
                </MorphingDialog>

                <MorphingDialog>
                    <MorphingDialogTrigger
                        aria-label={tCommon('edit')}
                        title={tCommon('edit')}
                        className="flex size-8 items-center justify-center rounded-lg bg-muted/60 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground active:scale-95"
                    >
                        <Pencil className="size-4" />
                    </MorphingDialogTrigger>
                    <MorphingDialogContainer>
                        <MorphingDialogContent
                            dismissOnClickOutside={false}
                            className="w-[min(420px,calc(100vw-2rem))] max-h-[85dvh] overflow-auto rounded-3xl border border-border bg-card p-5 text-card-foreground shadow-xl"
                        >
                            <APIKeyFormDialogBody
                                title={apiKey.name}
                                apiKey={apiKey}
                                isPending={isUpdating}
                                submitLabel={t('apiKey.form.save')}
                                onSubmit={onUpdate}
                            />
                        </MorphingDialogContent>
                    </MorphingDialogContainer>
                </MorphingDialog>

                <CopyIconButton
                    text={apiKey.api_key}
                    className="flex size-8 items-center justify-center rounded-lg bg-primary/10 text-primary transition-all hover:bg-primary hover:text-primary-foreground active:scale-95"
                    copyIconClassName="size-4"
                    checkIconClassName="size-4"
                />

                {!confirmDelete && (
                    <motion.button
                        type="button"
                        layoutId={deleteLayoutId}
                        aria-label={tCommon('delete')}
                        title={tCommon('delete')}
                        onClick={() => setConfirmDelete(true)}
                        className="flex size-8 items-center justify-center rounded-lg bg-destructive/10 text-destructive-text transition-colors hover:bg-destructive hover:text-destructive-foreground"
                    >
                        <Trash2 className="size-4" />
                    </motion.button>
                )}
            </div>

            <AnimatePresence>
                {confirmDelete && (
                    <motion.div
                        layoutId={deleteLayoutId}
                        className="absolute inset-0 flex items-center justify-center gap-2 bg-destructive p-3 rounded-xl"
                        transition={{ type: 'spring', stiffness: 400, damping: 30 }}
                    >
                        <button
                            type="button"
                            aria-label={t('apiKey.form.cancel')}
                            onClick={() => setConfirmDelete(false)}
                            className="flex size-8 items-center justify-center rounded-lg bg-destructive-foreground/20 text-destructive-foreground transition-all hover:bg-destructive-foreground/30 active:scale-95"
                        >
                            <X className="size-4" />
                        </button>
                        <button
                            type="button"
                            onClick={onDelete}
                            disabled={isDeleting}
                            className="flex-1 h-8 flex items-center justify-center gap-1.5 rounded-lg bg-destructive-foreground text-destructive text-sm font-medium transition-all hover:bg-destructive-foreground/90 active:scale-[0.98] disabled:opacity-50"
                        >
                            <Trash2 className="size-3.5" />
                            {isDeleting ? '...' : t('apiKey.form.confirm')}
                        </button>
                    </motion.div>
                )}
            </AnimatePresence>
        </motion.div>
    );
}

function APIKeyPanelBase({
    idPrefix,
    containerClassName,
    listClassName,
    renderHeaderExtra,
}: {
    idPrefix: string;
    containerClassName: string;
    listClassName: string;
    renderHeaderExtra?: () => React.ReactNode;
}) {
    const t = useTranslations('setting');
    const { data: apiKeys, isLoading: apiKeysLoading, error: apiKeysError } = useAPIKeyList();
    const createAPIKey = useCreateAPIKey();
    const updateAPIKey = useUpdateAPIKey();
    const deleteAPIKey = useDeleteAPIKey();

    const instanceId = useId();
    const deletePrefix = `${idPrefix}-delete-${instanceId}-`;
    const [deletingId, setDeletingId] = useState<number | null>(null);
    const [renderNow] = useState(() => Date.now());

    const apiKeyList = apiKeys ?? [];

    const handleDelete = (id: number) => {
        setDeletingId(id);
        deleteAPIKey.mutate(id, {
            onSuccess: () => {
                toast.success(t('apiKey.toast.deleteSuccess'));
            },
            onError: (error) => {
                const msg = error instanceof Error ? error.message : undefined;
                toast.error(t('apiKey.toast.deleteError'), { description: msg });
            },
            onSettled: () => setDeletingId((cur) => (cur === id ? null : cur)),
        });
    };

    const handleCreate = (data: APIKeyFormData, close: () => void) => {
        createAPIKey.mutate(data, {
            onSuccess: () => {
                toast.success(t('apiKey.toast.createSuccess'));
                close();
            },
            onError: (error) => {
                const msg = error instanceof Error ? error.message : undefined;
                toast.error(t('apiKey.toast.createError'), { description: msg });
            },
        });
    };

    const handleUpdate = (apiKey: APIKey, data: APIKeyFormData, close: () => void) => {
        updateAPIKey.mutate({ id: apiKey.id, ...data }, {
            onSuccess: () => {
                toast.success(t('apiKey.toast.updateSuccess'));
                close();
            },
            onError: (error) => {
                const msg = error instanceof Error ? error.message : undefined;
                toast.error(t('apiKey.toast.updateError'), { description: msg });
            },
        });
    };

    return (
        <div className={containerClassName}>
            <div className="flex items-center justify-between gap-3">
                <h2 className="text-lg font-bold text-card-foreground flex items-center gap-2">
                    <KeyRound className="h-5 w-5 shrink-0" />
                    {t('apiKey.title')}
                </h2>
                <div className="flex items-center gap-2">
                    <MorphingDialog>
                        <MorphingDialogTrigger
                            aria-label={t('apiKey.add')}
                            title={t('apiKey.add')}
                            className="h-9 w-9 flex items-center justify-center rounded-lg bg-muted/60 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
                        >
                            <Plus className="size-4" />
                        </MorphingDialogTrigger>
                        <MorphingDialogContainer>
                            <MorphingDialogContent
                                dismissOnClickOutside={false}
                                className="w-[min(420px,calc(100vw-2rem))] max-h-[85dvh] overflow-auto rounded-3xl border border-border bg-card p-5 text-card-foreground shadow-xl"
                            >
                                <APIKeyFormDialogBody
                                    title={t('apiKey.add')}
                                    isPending={createAPIKey.isPending}
                                    submitLabel={t('apiKey.form.create')}
                                    onSubmit={handleCreate}
                                />
                            </MorphingDialogContent>
                        </MorphingDialogContainer>
                    </MorphingDialog>
                    {renderHeaderExtra?.()}
                </div>
            </div>

            <div className={listClassName}>
                {apiKeysLoading ? (
                    <div className="h-full flex items-center justify-center text-sm text-muted-foreground">
                        <Loader className="size-4 animate-spin" />
                    </div>
                ) : apiKeysError ? (
                    <div className="h-full flex items-center justify-center text-sm text-destructive-text">
                        {t('apiKey.loadFailed')}
                    </div>
                ) : apiKeys?.length === 0 ? (
                    <div className="h-full flex items-center justify-center text-sm text-muted-foreground">
                        {t('apiKey.empty')}
                    </div>
                ) : (
                    <AnimatePresence>
                        {apiKeyList.map((apiKey) => (
                            <APIKeyKeyItem
                                key={apiKey.id}
                                apiKey={apiKey}
                                deleteLayoutId={`${deletePrefix}${apiKey.id}`}
                                isUpdating={updateAPIKey.isPending}
                                onUpdate={(data, close) => handleUpdate(apiKey, data, close)}
                                onDelete={() => handleDelete(apiKey.id)}
                                isDeleting={deleteAPIKey.isPending && deletingId === apiKey.id}
                                now={renderNow}
                            />
                        ))}
                    </AnimatePresence>
                )}
            </div>
        </div>
    );
}

function APIKeyDialogPanel() {
    const tCommon = useTranslations('common');
    const { setIsOpen } = useMorphingDialog();
    return (
        <APIKeyPanelBase
            idPrefix="apikey-dialog"
            containerClassName="rounded-3xl border border-border bg-card p-6 space-y-5 relative w-[min(calc(100vw-2rem),36rem)] max-w-full"
            listClassName="space-y-2 h-[min(calc(100dvh-10rem),34rem)] overflow-y-auto"
            renderHeaderExtra={() => (
                <button
                    type="button"
                    aria-label={tCommon('close')}
                    title={tCommon('close')}
                    onClick={() => setIsOpen(false)}
                    className="h-9 w-9 flex items-center justify-center rounded-lg bg-muted/60 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
                >
                    <X className="size-4" />
                </button>
            )}
        />
    );
}

export function SettingAPIKey() {
    const t = useTranslations('setting');
    return (
        <APIKeyPanelBase
            idPrefix="apikey"
            containerClassName="rounded-3xl border border-border bg-card p-6 space-y-5 relative"
            listClassName="space-y-2 h-36 overflow-y-auto"
            renderHeaderExtra={() => (
                <MorphingDialog>
                    <MorphingDialogTrigger
                        aria-label={t('apiKey.title')}
                        title={t('apiKey.title')}
                        className="h-9 w-9 flex items-center justify-center rounded-lg bg-muted/60 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
                    >
                        <Maximize2 className="size-4" />
                    </MorphingDialogTrigger>
                    <MorphingDialogContainer>
                        <MorphingDialogContent className="relative">
                            <APIKeyDialogPanel />
                        </MorphingDialogContent>
                    </MorphingDialogContainer>
                </MorphingDialog>
            )}
        />
    );
}
