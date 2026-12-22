import { useState } from 'react';
import { ChevronLeft, HelpCircle, Loader2, Plus, RefreshCw, Trash2 } from 'lucide-react';
import { toast } from 'sonner';
import { useTranslations } from 'use-intl';
import {
    Protocol,
    type ChannelDetail,
    useChannelDetail,
    useCreateChannel,
    useUpdateChannel,
} from '@/api/channel';
import { ApiError } from '@/api/client';
import { CHANNEL_PRESETS, getChannelPresetLabel, type ChannelPreset } from '@/lib/channel-presets';
import { useMorphingDialog } from '@/components/ui/morphing-dialog';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { FormGrants } from './FormGrants';
import { FormKeys } from './FormKeys';
import { useModelProbe } from './probe';
import { IconButton } from '@/components/common/IconButton';
import { useSettingStore } from '@/stores/setting';
import {
    channelFormHeight,
    emptyFormState,
    fromChannel,
    toChannelDetail,
    type ChannelFormState,
} from './state';

type StepID = 'preset' | 'connection' | 'keys' | 'grants' | 'advanced';

// ChannelForm 新建与编辑共用; 编辑时按 id 取回整份配置, 到齐后再进表单。
// 配置不随渠道列表下发, 故编辑必然要等这一趟请求; 占位与表单同高, 弹窗不会因此跳动。
export function ChannelForm({ channelId, onBack }: {
    channelId?: number;
    onBack?: () => void; // 编辑态由统计视图切入, 给出返回入口; 新建态没有可返回的视图。
}) {
    const t = useTranslations('channel.form');
    const tCommon = useTranslations('common');
    const { setIsOpen } = useMorphingDialog();
    const { data: detail, isPending, isError, refetch } = useChannelDetail(channelId);

    if (channelId === undefined) {
        return <ChannelFormFields />;
    }
    if (!detail) {
        return (
            <div className={`flex flex-col items-center justify-center gap-3 px-4 text-center ${channelFormHeight}`}>
                {isPending && !isError ? (
                    <div role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
                        <Loader2 className="size-4 animate-spin" />
                        <span>{t('detailLoading')}</span>
                    </div>
                ) : (
                    <p className="text-sm text-destructive-text">
                        {isError ? t('detailFailed') : tCommon('empty')}
                    </p>
                )}
                <div className="flex flex-wrap items-center justify-center gap-2">
                    {isError && (
                        <Button type="button" variant="outline" size="sm" className="rounded-xl" onClick={() => void refetch()}>
                            {tCommon('retry')}
                        </Button>
                    )}
                    {onBack && (
                        <Button type="button" variant="secondary" size="sm" className="rounded-xl" onClick={onBack}>
                            {tCommon('back')}
                        </Button>
                    )}
                    <Button type="button" variant="ghost" size="sm" className="rounded-xl" onClick={() => setIsOpen(false)}>
                        {tCommon('close')}
                    </Button>
                </div>
            </div>
        );
    }
    return (
        <ChannelFormFields
            channel={detail}
            onBack={onBack}
            onReload={async () => {
                const result = await refetch();
                if (result.error) throw result.error;
                return result.data;
            }}
        />
    );
}

// ChannelFormFields 承载表单本体; 初始状态在挂载时定稿, 故必须等配置到齐后才渲染。
// 新建从模板步骤起, 编辑跳过模板直接进连接步骤; 步骤顺序即数据依赖顺序:
// 模板给出地址与路径 -> 拉取需要地址与凭据 -> 授权引用凭据与模型。
function ChannelFormFields({ channel, onBack, onReload }: {
    channel?: ChannelDetail;
    onBack?: () => void;
    onReload?: () => Promise<ChannelDetail | undefined>;
}) {
    const t = useTranslations('channel.form');
    const locale = useSettingStore((state) => state.locale);
    const { isOpen, setIsOpen } = useMorphingDialog();
    const createChannel = useCreateChannel();
    const updateChannel = useUpdateChannel();
    const [state, setState] = useState<ChannelFormState>(channel ? fromChannel(channel) : emptyFormState);
    const [step, setStep] = useState<StepID>(channel ? 'connection' : 'preset');
    const [hasRevisionConflict, setHasRevisionConflict] = useState(false);
    const [isReloading, setIsReloading] = useState(false);
    const probe = useModelProbe(isOpen, state, setState);
    const isPending = createChannel.isPending || updateChannel.isPending || isReloading;
    // 新建与编辑弹窗可同时存在, 控件 id 需按渠道隔离。
    const idPrefix = channel ? `channel-${channel.id}` : 'new-channel';

    // 后端会拒的四项在此先挡: 名称与地址非空, 路径以 / 开头, 至少一份填了 Key 的凭据, 至少一个模型。
    const canSubmit = state.name.trim() !== ''
        && state.base_url.trim() !== ''
        && [state.openai_chat_completion_path, state.openai_response_path, state.anthropic_message_path]
            .every((path) => path === '' || path.startsWith('/'))
        && state.keys.length > 0
        && state.keys.every((k) => k.key.trim() !== '')
        && state.models.length > 0
        && state.models.every((name) => (state.modelProtocols.get(name) ?? 0) !== 0);

    const steps: { id: StepID; label: string }[] = [
        ...(channel ? [] : [{ id: 'preset' as StepID, label: t('stepPreset') }]),
        { id: 'connection', label: t('stepConnection') },
        { id: 'keys', label: t('stepKeys') },
        { id: 'grants', label: t('stepGrants') },
        { id: 'advanced', label: t('stepAdvanced') },
    ];

    const applyPreset = (preset: ChannelPreset) => {
        setState({
            ...state,
            name: state.name || getChannelPresetLabel(preset, locale),
            dialect: preset.dialect,
            base_url: preset.base_url,
            openai_chat_completion_path: preset.openai_chat_completion_path,
            openai_response_path: preset.openai_response_path,
            anthropic_message_path: preset.anthropic_message_path,
        });
        setStep('connection');
    };

    // 上游协议声明改变时同步模型协议位: 声明非 0 时所有模型统一采用声明值；切回自动时保留当前值。
    const changeProtocols = (protocols: number) => setState((prev) => {
        const modelProtocols = new Map(prev.modelProtocols);
        if (protocols !== 0) for (const model of prev.models) modelProtocols.set(model, protocols);
        return { ...prev, protocols, modelProtocols };
    });

    const protocolOptions = [
        { value: 0, label: t('upstreamProtocolAuto') },
        { value: Protocol.OpenAIChatCompletion, label: t('protocolChat') },
        { value: Protocol.OpenAIResponse, label: t('protocolResponse') },
        { value: Protocol.AnthropicMessage, label: t('protocolMessage') },
        { value: Protocol.OpenAIChatCompletion | Protocol.OpenAIResponse, label: `${t('protocolChat')} + ${t('protocolResponse')}` },
        { value: Protocol.OpenAIChatCompletion | Protocol.AnthropicMessage, label: `${t('protocolChat')} + ${t('protocolMessage')}` },
        { value: Protocol.OpenAIResponse | Protocol.AnthropicMessage, label: `${t('protocolResponse')} + ${t('protocolMessage')}` },
        { value: Protocol.OpenAIChatCompletion | Protocol.OpenAIResponse | Protocol.AnthropicMessage, label: `${t('protocolChat')} + ${t('protocolResponse')} + ${t('protocolMessage')}` },
    ];

    const reloadLatest = async () => {
        if (!onReload || isReloading) return;
        setIsReloading(true);
        try {
            const latest = await onReload();
            if (latest) {
                probe.resetAll();
                setState(fromChannel(latest));
                setHasRevisionConflict(false);
            }
        } catch (error) {
            toast.error(error instanceof Error ? error.message : t('detailFailed'));
        } finally {
            setIsReloading(false);
        }
    };

    // 新建与编辑都一趟完成且都提交整份配置: 授权按名称引用, 与凭据和模型在同一次请求里原子生效。
    // 探测队列尚未结束时阻止静默提交部分结果，需等待完成或手动停止探测。
    const submit = (event: React.FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        if (!canSubmit || probe.isProbing) return;
        const detail = toChannelDetail(state, channel?.id ?? 0);
        if (channel) {
            updateChannel.mutate(detail, {
                onSuccess: () => {
                    setHasRevisionConflict(false);
                    setIsOpen(false);
                },
                onError: (error) => {
                    if (error instanceof ApiError && error.status === 409) {
                        setHasRevisionConflict(true);
                        toast.error(t('revisionConflict'));
                        return;
                    }
                    toast.error(error.message);
                },
            });
        } else {
            createChannel.mutate(detail, {
                onSuccess: () => setIsOpen(false),
                onError: (error) => toast.error(error.message),
            });
        }
    };

    // 表单高度固定, 否则切换步骤时弹窗会随内容高度跳动; 内容更高的步骤由步骤区内部滚动消化。
    // 各步骤首行统一落在同一水平线: connection 与 advanced 的首行是无边框文案, 补 8px 才能与步骤导航的按钮文案对齐;
    // keys 与 grants 的首行是 36px 控件行, 文案居中后天然齐平, 无需补白。步骤区自带 4px 内边距供焦点环显示。
    // 高度与编辑弹窗外层共用 channelFormHeight, 两处不能各写一份, 否则底部按钮会被外框裁掉。
    // calc 一项夹住矮屏, 弹窗不提供滚动, 内容超出视口时底部按钮会点不到。详情视图取同一高度以对齐尺寸。
    return (
        <form onSubmit={submit} className={`flex flex-col md:flex-row gap-6 ${channelFormHeight}`}>
            <nav className="md:w-28 shrink-0 flex md:flex-col gap-1 overflow-x-auto pt-1">
                {steps.map((s) => (
                    <button
                        key={s.id}
                        type="button"
                        onClick={() => setStep(s.id)}
                        className={`rounded-xl px-3 py-2 text-left text-sm font-medium whitespace-nowrap transition-colors ${step === s.id ? 'bg-muted' : 'text-muted-foreground hover:bg-muted/50'}`}
                    >
                        {s.label}
                    </button>
                ))}
                {/* 返回统计的入口与步骤同列, 顶到底部与步骤拉开距离, 表明它不是其中一步。
                    窄屏下步骤横向排布, 此时它跟在末尾, mt-auto 不生效。 */}
                {onBack && (
                    <button
                        type="button"
                        onClick={onBack}
                        className="md:mt-auto flex items-center gap-1.5 rounded-xl px-3 py-2 text-left text-sm whitespace-nowrap text-muted-foreground transition-colors hover:bg-muted/50"
                    >
                        <ChevronLeft className="size-4 shrink-0" />
                        {t('backToStats')}
                    </button>
                )}
            </nav>

            <div className="flex-1 min-w-0 flex flex-col min-h-0">
                <div className={`flex-1 min-h-0 p-1 ${step === 'keys' || step === 'grants' ? 'overflow-hidden' : 'overflow-y-auto overscroll-contain'}`}>
                    {step === 'preset' && (
                        <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                            {CHANNEL_PRESETS.map((preset) => (
                                <button
                                    key={preset.id}
                                    type="button"
                                    onClick={() => applyPreset(preset)}
                                    className="flex items-center gap-4 rounded-xl border border-border px-5 py-4 hover:bg-muted/50 transition-colors"
                                >
                                    <preset.Icon className={`size-7 shrink-0 ${preset.iconClassName ?? ''}`} />
                                    <span className="min-w-0 text-left">
                                        <span className="block truncate text-lg font-semibold">{getChannelPresetLabel(preset, locale)}</span>
                                        <span className="block truncate text-xs text-muted-foreground">{preset.description[locale]}</span>
                                    </span>
                                </button>
                            ))}
                        </div>
                    )}

                    {step === 'connection' && (
                        <div className="space-y-4 pt-2">
                            <div className="space-y-2">
                                <Label htmlFor={`${idPrefix}-name`}>{t('name')}</Label>
                                <Input
                                    id={`${idPrefix}-name`}
                                    value={state.name}
                                    onChange={(e) => setState({ ...state, name: e.target.value })}
                                    className="rounded-xl"
                                    required
                                />
                            </div>
                            <div className="space-y-2">
                                <Label htmlFor={`${idPrefix}-base-url`}>{t('baseUrl')}</Label>
                                <Input
                                    id={`${idPrefix}-base-url`}
                                    type="url"
                                    value={state.base_url}
                                    onChange={(e) => setState({ ...state, base_url: e.target.value })}
                                    className="rounded-xl"
                                    required
                                />
                            </div>
                            <div className="space-y-2">
                                <div className="flex items-center gap-1.5">
                                    <Label htmlFor={`${idPrefix}-protocols`}>{t('upstreamProtocol')}</Label>
                                    <Tooltip>
                                        <TooltipTrigger asChild>
                                            <button
                                                type="button"
                                                aria-label={t('upstreamProtocolHint')}
                                                className="inline-flex shrink-0 cursor-help items-center justify-center text-muted-foreground transition-colors hover:text-foreground"
                                            >
                                                <HelpCircle className="size-3.5" />
                                            </button>
                                        </TooltipTrigger>
                                        <TooltipContent side="top" className="max-w-72">
                                            {t('upstreamProtocolHint')}
                                        </TooltipContent>
                                    </Tooltip>
                                </div>
                                <Select value={String(state.protocols)} onValueChange={(value) => changeProtocols(Number(value))}>
                                    <SelectTrigger id={`${idPrefix}-protocols`} className="w-full rounded-xl">
                                        <SelectValue />
                                    </SelectTrigger>
                                    <SelectContent>
                                        {protocolOptions.map((option) => (
                                            <SelectItem key={option.value} value={String(option.value)}>{option.label}</SelectItem>
                                        ))}
                                    </SelectContent>
                                </Select>
                            </div>
                            <div className="space-y-2.5 rounded-xl border border-border/50 bg-muted/30 p-3">
                                <p className="text-[11px] leading-relaxed text-muted-foreground">
                                    <span className="font-medium text-foreground">{t('protocolPaths')}</span>
                                    <span className="mx-1.5 opacity-50">·</span>
                                    {t('protocolPathsHint')}
                                </p>
                                {([
                                    ['openai_chat_completion_path', 'OpenAI Chat'],
                                    ['openai_response_path', 'OpenAI Responses'],
                                    ['anthropic_message_path', 'Anthropic'],
                                ] as const).map(([field, label]) => (
                                    <div key={field} className="space-y-1">
                                        <Label htmlFor={`${idPrefix}-${field}`} className="text-[11px] font-normal text-muted-foreground">{label}</Label>
                                        <Input
                                            id={`${idPrefix}-${field}`}
                                            value={state[field]}
                                            onChange={(e) => setState({ ...state, [field]: e.target.value })}
                                            aria-invalid={state[field] !== '' && !state[field].startsWith('/')}
                                            className="h-8 rounded-lg bg-background font-mono text-xs dark:bg-background md:text-xs"
                                        />
                                    </div>
                                ))}
                            </div>
                            <div className="flex flex-wrap items-center gap-6">
                                {([['enabled', t('enabled')], ['proxy', t('proxy')]] as const).map(([field, label]) => (
                                    <label key={field} className="flex items-center gap-2 cursor-pointer">
                                        <Switch
                                            checked={state[field]}
                                            onCheckedChange={(checked) => setState({ ...state, [field]: checked })}
                                        />
                                        <span className="text-sm">{label}</span>
                                    </label>
                                ))}
                            </div>
                        </div>
                    )}

                    {step === 'keys' && <FormKeys state={state} setState={setState} probe={probe} />}
                    {step === 'grants' && <FormGrants state={state} setState={setState} />}

                    {step === 'advanced' && (
                        <div className="space-y-4 pt-2">
                            {([
                                ['channel_proxy', t('channelProxy')],
                                ['match_regex', t('matchRegex')],
                            ] as const).map(([field, label]) => (
                                <div key={field} className="space-y-2">
                                    <Label htmlFor={`${idPrefix}-${field}`}>{label}</Label>
                                    <Input
                                        id={`${idPrefix}-${field}`}
                                        value={state[field]}
                                        onChange={(e) => setState({ ...state, [field]: e.target.value })}
                                        className="rounded-xl"
                                    />
                                </div>
                            ))}
                            <div className="space-y-2">
                                <Label htmlFor={`${idPrefix}-param-override`}>{t('paramOverride')}</Label>
                                <textarea
                                    id={`${idPrefix}-param-override`}
                                    value={state.param_override}
                                    onChange={(e) => setState({ ...state, param_override: e.target.value })}
                                    className="min-h-24 w-full rounded-xl border border-border bg-background px-3 py-2 text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                                />
                            </div>

                            <div className="space-y-2">
                                <div className="flex items-center justify-between">
                                    <Label>{t('customHeader')}</Label>
                                    <IconButton
                                        onClick={() => setState({
                                            ...state,
                                            custom_header: [...state.custom_header, { header_key: '', header_value: '' }],
                                        })}
                                        className="size-9"
                                        tip={t('customHeaderAdd')}
                                    >
                                        <Plus className="size-4" />
                                    </IconButton>
                                </div>
                                {/* 列名只在有行时出现, 两列各占一半, 与下方输入框对齐; 末尾留出删除按钮的宽度。 */}
                                {state.custom_header.length > 0 && (
                                    <div className="flex items-center gap-2">
                                        <Label className="flex-1 text-muted-foreground">{t('customHeaderKey')}</Label>
                                        <Label className="flex-1 text-muted-foreground">{t('customHeaderValue')}</Label>
                                        <span className="size-9 shrink-0" />
                                    </div>
                                )}
                                {state.custom_header.map((header, idx) => (
                                    <div key={idx} className="flex items-center gap-2">
                                        {(['header_key', 'header_value'] as const).map((field) => {
                                            const fieldLabel = t(field === 'header_key' ? 'customHeaderKey' : 'customHeaderValue');
                                            return (
                                                <Input
                                                    key={field}
                                                    value={header[field]}
                                                    aria-label={fieldLabel}
                                                    placeholder={fieldLabel}
                                                    onChange={(e) => setState({
                                                        ...state,
                                                        custom_header: state.custom_header.map((h, i) =>
                                                            i === idx ? { ...h, [field]: e.target.value } : h),
                                                    })}
                                                    className="rounded-xl flex-1"
                                                />
                                            );
                                        })}
                                        <IconButton
                                            onClick={() => setState({
                                                ...state,
                                                custom_header: state.custom_header.filter((_, i) => i !== idx),
                                            })}
                                            className="size-9 hover:text-destructive-text"
                                            tip={t('delete')}
                                        >
                                            <Trash2 className="size-4" />
                                        </IconButton>
                                    </div>
                                ))}
                            </div>
                        </div>
                    )}
                </div>

                {hasRevisionConflict && (
                    <div role="alert" className="mt-3 flex items-center justify-between gap-3 rounded-xl border border-destructive/30 bg-destructive/10 px-3 py-2 text-xs text-destructive-text">
                        <span>{t('revisionConflict')}</span>
                        <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            disabled={isReloading}
                            onClick={reloadLatest}
                            className="h-7 shrink-0 gap-1.5 rounded-lg border-destructive/30 bg-background text-destructive-text hover:bg-destructive/10 hover:text-destructive-text"
                        >
                            <RefreshCw className={`size-3.5 ${isReloading ? 'animate-spin' : ''}`} />
                            {t('reloadLatest')}
                        </Button>
                    </div>
                )}

                <div className="shrink-0 flex flex-wrap items-center justify-end gap-2 pt-4">
                    {probe.isProbing && (
                        <div role="status" aria-live="polite" className="mr-auto flex min-w-0 items-center gap-2 text-xs text-muted-foreground">
                            <RefreshCw className="size-3.5 shrink-0 animate-spin text-primary" />
                            <span className="truncate tabular-nums">
                                {t('probeInProgressHint', {
                                    completed: probe.queueProgress.completed,
                                    total: probe.queueProgress.total,
                                })}
                            </span>
                            <Button
                                type="button"
                                size="sm"
                                variant="ghost"
                                onClick={probe.stopAll}
                                className="h-7 shrink-0 rounded-lg px-2 text-xs"
                            >
                                {t('batchProbeStop')}
                            </Button>
                        </div>
                    )}
                    <Button
                        type="button"
                        variant="secondary"
                        onClick={() => setIsOpen(false)}
                        className="rounded-xl h-9 px-4"
                    >
                        {t('cancel')}
                    </Button>
                    <Button type="submit" disabled={isPending || !canSubmit || probe.isProbing} className="rounded-xl h-9 px-4">
                        {channel ? t('save') : t('submit')}
                    </Button>
                </div>
            </div>
        </form>
    );
}
