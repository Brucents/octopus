import { Fragment, useEffect, useMemo, useRef, useState } from 'react';
import {
    Activity,
    Check,
    CheckCircle2,
    Clock,
    Copy,
    DollarSign,
    Download,
    Eye,
    EyeOff,
    FileText,
    MessageSquare,
    Pencil,
    Share2,
    Search,
    Trash2,
    X,
} from 'lucide-react';
import { snapdom } from '@zumer/snapdom';
import { toast } from 'sonner';
import { useTranslations } from 'use-intl';
import { type ChannelKeyRuntime, type ChannelStatsFormatted, useChannelHealth, useDeleteChannel, useResetKeyHealth } from '@/api/channel';
import { type StatsMetricsFormatted } from '@/api/stats';
import { useMorphingDialog } from '@/components/ui/morphing-dialog';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { cn } from '@/lib/utils';

type FormattedMetric = StatsMetricsFormatted['request_count'];

// 模型统计的排序维度
type ModelSortKey = 'cost' | 'count' | 'tokens';

// 成功率百分比, 无请求时按 0 处理
const successRate = (success: number, failed: number) => {
    const total = success + failed;
    return total > 0 ? (success / total) * 100 : 0;
};

// MetricValue 统一渲染数值与单位
function MetricValue({ metric }: { metric: FormattedMetric }) {
    return (
        <span>
            {metric.formatted.value}
            <span className="ml-0.5 text-xs font-normal text-muted-foreground">{metric.formatted.unit}</span>
        </span>
    );
}

// ChannelStats 展示单个渠道的汇总指标与模型排行, 布局随容器宽度自适应, 并可导出为分享图
// 统计自带渠道名称与模型清单, 由 /channel/stats 一并给出
// 渠道的编辑与删除入口也在此: 卡片只负责打开弹窗, 需要看清指标后才动手的操作都收在头部
export function ChannelStats({ channel, onEdit }: {
    channel: ChannelStatsFormatted;
    onEdit: () => void; // 切换同一弹窗到编辑表单。
}) {
    const t = useTranslations('channel.stats');
    const tCommon = useTranslations('common');
    const tToolbar = useTranslations('toolbar');
    const { setIsOpen } = useMorphingDialog();
    const deleteChannel = useDeleteChannel();
    const [modelSort, setModelSort] = useState<ModelSortKey>('cost');
    const [rightTab, setRightTab] = useState<'models' | 'keys'>('models');
    const healthQuery = useChannelHealth(channel.channel_id, rightTab === 'keys');
    const health = channel.key_health_summary;
    // 隐藏渠道名称, 分享图也跟随此状态
    const [isNameHidden, setIsNameHidden] = useState(false);
    // 删除需二次确认, 确认态下换成取消与确认两个键
    const [isConfirmingDelete, setIsConfirmingDelete] = useState(false);
    const [isSharing, setIsSharing] = useState(false);
    // 分享图预览, url 用于展示, blob 用于复制和下载
    const [preview, setPreview] = useState<{ url: string; blob: Blob } | null>(null);
    // 分享截图的源节点
    const contentRef = useRef<HTMLDivElement>(null);
    const metrics = channel.formatted;

    // 预览关闭或组件卸载时释放临时对象 URL
    useEffect(() => () => {
        if (preview) URL.revokeObjectURL(preview.url);
    }, [preview]);

    // 渠道汇总指标, 次要行承载成功率与输入/输出明细
    const summary: { icon: React.ReactNode; label: string; value: React.ReactNode; sub?: React.ReactNode }[] = [
        {
            icon: <Activity className="size-3.5 text-chart-1" />,
            label: t('totalRequests'),
            value: <MetricValue metric={metrics.request_count} />,
            sub: (
                <>
                    <span className="text-primary">{metrics.request_success.formatted.value}</span>
                    <span className="text-muted-foreground/40">/</span>
                    <span className="text-destructive-text">{metrics.request_failed.formatted.value}</span>
                    <span className="text-muted-foreground/40">·</span>
                    <span>{successRate(metrics.request_success.raw, metrics.request_failed.raw).toFixed(1)}%</span>
                </>
            ),
        },
        {
            icon: <FileText className="size-3.5 text-chart-3" />,
            label: t('totalToken'),
            value: <MetricValue metric={metrics.total_token} />,
            sub: (
                <>
                    <span>↓ {metrics.input_token.formatted.value}{metrics.input_token.formatted.unit}</span>
                    <span>↑ {metrics.output_token.formatted.value}{metrics.output_token.formatted.unit}</span>
                </>
            ),
        },
        {
            icon: <DollarSign className="size-3.5 text-chart-5" />,
            label: t('totalCost'),
            value: <MetricValue metric={metrics.total_cost} />,
            sub: (
                <>
                    <span>↓ {metrics.input_cost.formatted.value}{metrics.input_cost.formatted.unit}</span>
                    <span>↑ {metrics.output_cost.formatted.value}{metrics.output_cost.formatted.unit}</span>
                </>
            ),
        },
        {
            icon: <Clock className="size-3.5 text-primary" />,
            label: t('avgWaitTime'),
            value: <MetricValue metric={metrics.wait_time} />,
        },
    ];

    // 模型级统计: 按当前维度排序并计算占比, 各项格式化已由查询层完成
    const modelStats = useMemo(() => {
        const items = channel.models.map((channelModel) => {
            const { formatted } = channelModel;
            return {
                id: channelModel.model_id,
                name: channelModel.model_name,
                weight: modelSort === 'cost'
                    ? formatted.total_cost.raw
                    : modelSort === 'tokens' ? formatted.total_token.raw : formatted.request_count.raw,
                rate: successRate(formatted.request_success.raw, formatted.request_failed.raw),
                count: formatted.request_count,
                tokens: formatted.total_token,
                cost: formatted.total_cost,
            };
        });

        const total = items.reduce((sum, item) => sum + item.weight, 0);
        return items
            .sort((a, b) => b.weight - a.weight || a.name.localeCompare(b.name))
            .map((item) => ({ ...item, share: total > 0 ? (item.weight / total) * 100 : 0 }));
    }, [channel.models, modelSort]);

    const sortOptions: { key: ModelSortKey; label: string }[] = [
        { key: 'cost', label: t('sortByCost') },
        { key: 'count', label: t('sortByCount') },
        { key: 'tokens', label: t('sortByTokens') },
    ];

    // 把统计区克隆进屏外的固定宽度卡片再截图, 容器查询使分享图不受当前屏幕宽度影响
    const handleShare = async () => {
        if (!contentRef.current) return;

        const stage = document.createElement('div');
        stage.className = 'rounded-3xl bg-card px-4 py-2 text-card-foreground';
        // 宽度与桌面端弹窗卡片一致, 定位到屏外避免闪动
        Object.assign(stage.style, { position: 'fixed', top: '0', left: '-10000px', width: '768px' });
        const content = contentRef.current.cloneNode(true) as HTMLDivElement;
        // 分享仍保留原有模型排行，切换控件与运行态凭据列表不进入截图。
        content.querySelector('[data-share-model-heading]')?.classList.remove('hidden');
        const models = content.querySelector<HTMLElement>('[data-share-models]');
        if (models) models.style.display = 'contents';
        const sort = content.querySelector<HTMLElement>('[data-share-model-sort]');
        if (sort) sort.style.display = 'flex';
        stage.appendChild(content);
        document.body.appendChild(stage);

        setIsSharing(true);
        try {
            const blob = await snapdom.toBlob(stage, {
                type: 'png',
                scale: 2,
                embedFonts: true,
                exclude: ['[data-share-exclude]'],
                excludeMode: 'remove',
            });
            setPreview({ url: URL.createObjectURL(blob), blob });
        } catch (error) {
            toast.error(error instanceof Error ? error.message : String(error));
        } finally {
            stage.remove();
            setIsSharing(false);
        }
    };

    const handleCopyImage = async () => {
        if (!preview) return;
        try {
            await navigator.clipboard.write([new ClipboardItem({ 'image/png': preview.blob })]);
            toast.success(tCommon('copy.success'));
        } catch {
            toast.error(tCommon('copy.failed'));
        }
    };

    const handleDownloadImage = () => {
        if (!preview) return;
        const link = document.createElement('a');
        link.href = preview.url;
        link.download = `channel-${channel.channel_id}.png`;
        link.click();
    };

    useEffect(() => {
        if (!preview) return;
        const handleKeyDown = (event: KeyboardEvent) => {
            if (event.key === 'Escape') {
                event.preventDefault();
                event.stopImmediatePropagation();
                setPreview(null);
            }
        };
        document.addEventListener('keydown', handleKeyDown, true);
        return () => document.removeEventListener('keydown', handleKeyDown, true);
    }, [preview]);

    return (
        // 外层非滚动承载分享预览遮罩；内层滚动容器承载统计正文，避免窄屏滚动后预览错位。
        <div className="relative h-full">
            <div className="h-full overflow-y-auto overscroll-contain">
                <div ref={contentRef} className="@container/stats cursor-default flex min-h-full flex-col">
                    <div className="grid flex-1 gap-4 @2xl/stats:grid-cols-[minmax(0,260px)_minmax(0,1fr)]">
                        {/* 左列: 渠道汇总 */}
                        <section className="flex min-h-0 flex-col gap-2">
                            <div className="flex min-h-6 items-center gap-1">
                                <h3 className={`min-w-0 flex-1 truncate text-xs font-semibold tracking-wider text-muted-foreground ${isNameHidden ? 'select-none blur-[3px]' : ''}`}>
                                    {channel.channel_name}
                                </h3>
                                <div data-share-exclude className="flex shrink-0 items-center gap-0.5">
                                    <button
                                        type="button"
                                        onClick={() => setIsNameHidden(!isNameHidden)}
                                        aria-pressed={isNameHidden}
                                        aria-label={tToolbar('hideChannelName')}
                                        title={tToolbar('hideChannelName')}
                                        className="flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:text-foreground disabled:opacity-50"
                                    >
                                        {isNameHidden ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
                                    </button>
                                    <button
                                        type="button"
                                        onClick={handleShare}
                                        disabled={isSharing}
                                        aria-label={tToolbar('share')}
                                        title={tToolbar('share')}
                                        className="flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:text-foreground disabled:opacity-50"
                                    >
                                        <Share2 className="size-3.5" />
                                    </button>
                                    {isConfirmingDelete ? (
                                        <>
                                            <button
                                                type="button"
                                                onClick={() => setIsConfirmingDelete(false)}
                                                aria-label={t('cancel')}
                                                className="flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:text-foreground"
                                            >
                                                <X className="size-3.5" />
                                            </button>
                                            {/* 删除成功后该渠道已不存在, 连带关掉弹窗 */}
                                            <button
                                                type="button"
                                                onClick={() => deleteChannel.mutate(channel.channel_id, {
                                                    onSuccess: () => setIsOpen(false),
                                                })}
                                                disabled={deleteChannel.isPending}
                                                aria-label={t('confirmDelete')}
                                                className="flex size-6 items-center justify-center rounded-md text-destructive-text transition-colors hover:text-destructive-text/70 disabled:opacity-50"
                                            >
                                                <Check className="size-3.5" />
                                            </button>
                                        </>
                                    ) : (
                                        <>
                                            <button
                                                type="button"
                                                onClick={onEdit}
                                                aria-label={t('edit')}
                                                className="flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:text-foreground"
                                            >
                                                <Pencil className="size-3.5" />
                                            </button>
                                            <button
                                                type="button"
                                                onClick={() => setIsConfirmingDelete(true)}
                                                aria-label={t('delete')}
                                                className="flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:text-destructive-text"
                                            >
                                                <Trash2 className="size-3.5" />
                                            </button>
                                        </>
                                    )}
                                    <button
                                        type="button"
                                        onClick={() => setIsOpen(false)}
                                        aria-label={tCommon('close')}
                                        title={tCommon('close')}
                                        className="ml-0.5 flex size-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:text-foreground"
                                    >
                                        <X className="size-3.5" />
                                    </button>
                                </div>
                            </div>
                    {/* 宽屏下四项各占四分之一列高: 行数与 summary 的项数一致, 等分由 grid-rows-4 表达。 */}
                    <dl className="grid grid-cols-2 gap-2 @md/stats:grid-cols-4 @2xl/stats:flex-1 @2xl/stats:grid-cols-1 @2xl/stats:grid-rows-4">
                        {summary.map(({ icon, label, value, sub }) => (
                            <div key={label} className="flex flex-col rounded-2xl border bg-card p-3">
                                <dt className="flex items-center gap-1.5 text-xs text-muted-foreground">
                                    {icon}
                                    <span className="truncate">{label}</span>
                                </dt>
                                <dd className="mt-auto pt-2 text-right">
                                    <span className="block text-lg font-bold tabular-nums text-card-foreground">{value}</span>
                                    {sub && (
                                        <span className="mt-0.5 flex flex-wrap items-center justify-end gap-x-2 text-[11px] tabular-nums text-muted-foreground">
                                            {sub}
                                        </span>
                                    )}
                                </dd>
                            </div>
                        ))}
                    </dl>
                </section>

                {/* 右列: 模型统计, 仅列出当前维度下的前五名 */}
                <section className="flex min-h-0 flex-col gap-2">
                    {/* 与左列表头取同一下限, 两列的卡片顶边才对齐。 */}
                    <div className="flex min-h-6 flex-wrap items-center justify-between gap-2">
                        <h4 data-share-model-heading className="hidden text-xs font-semibold text-muted-foreground">{t('models')} ({channel.models.length})</h4>
                        <div data-share-exclude className="flex items-center gap-1.5 text-xs tabular-nums">
                            <button type="button" aria-pressed={rightTab === 'models'} onClick={() => setRightTab('models')} className={rightTab === 'models' ? 'font-medium text-foreground' : 'text-muted-foreground hover:text-foreground'}>{t('models')} ({channel.models.length})</button>
                            <span aria-hidden="true" className="text-muted-foreground/40">/</span>
                            <button type="button" aria-pressed={rightTab === 'keys'} onClick={() => setRightTab('keys')} className={rightTab === 'keys' ? 'flex items-center gap-1 font-medium text-foreground' : 'flex items-center gap-1 text-muted-foreground hover:text-foreground'}>
                                {t('keyHealth')} ({healthQuery.data?.length ?? health.total})
                                {health.cooling + health.invalid > 0 && <span className={'size-1.5 rounded-full ' + (health.invalid > 0 ? 'bg-destructive' : 'bg-orange-500')} aria-label={t('keyHealthIssues', { count: health.cooling + health.invalid })} />}
                            </button>
                        </div>
                        <div data-share-model-sort className="shrink-0 items-center text-xs" style={{ display: rightTab === 'models' ? 'flex' : 'none' }}>
                            {sortOptions.map(({ key, label }, index) => (
                                <Fragment key={key}>
                                    {index > 0 && <span aria-hidden="true" className="mx-1 text-muted-foreground/40">/</span>}
                                    <button
                                        type="button"
                                        onClick={() => setModelSort(key)}
                                        aria-pressed={modelSort === key}
                                        className={`transition-colors ${modelSort === key
                                            ? 'font-medium text-foreground'
                                            : 'text-muted-foreground hover:text-foreground'}`}
                                    >
                                        {label}
                                    </button>
                                </Fragment>
                            ))}
                        </div>
                    </div>
                    {rightTab === 'keys' && (
                        <div data-share-exclude className="flex flex-1 flex-col">
                            <ChannelKeyHealthList keys={healthQuery.data} loading={healthQuery.isPending} error={healthQuery.isError} retry={() => { void healthQuery.refetch(); }} />
                        </div>
                    )}

                    {/* 宽屏下五项等分右列剩余高度, 与左列同为 grid 等分; 窄屏按内容取高。
                        行数固定为 5 而不是随模型数变化: 不足 5 个时行高仍按五等分, 两列的卡片高度才一致;
                        超出的模型不显示, 这里是排行摘要而非完整列表。 */}
                    <div data-share-models style={{ display: rightTab === 'models' ? 'contents' : 'none' }}>
                        {modelStats.length === 0 ? (
                            <div className="flex items-center justify-center rounded-2xl border bg-card p-6 text-center text-xs text-muted-foreground @2xl/stats:flex-1">
                                {t('noModels')}
                            </div>
                        ) : (
                            <ul className="@container/models grid gap-2 @2xl/stats:flex-1 @2xl/stats:grid-rows-5">
                                {modelStats.slice(0, 5).map((model) => (
                                    <li
                                        key={model.id}
                                        className="grid gap-2 rounded-2xl border bg-card p-3 @md/models:grid-cols-[minmax(0,1fr)_auto] @md/models:items-center @md/models:gap-4"
                                    >
                                        <div className="min-w-0 space-y-1.5">
                                            <span className="block truncate text-sm font-medium text-card-foreground">{model.name}</span>
                                            <div className="flex items-center gap-2">
                                                <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-muted">
                                                    <div className="h-full rounded-full bg-primary" style={{ width: `${model.share}%` }} />
                                                </div>
                                                <span className="w-8 shrink-0 text-right text-[10px] tabular-nums text-muted-foreground">
                                                    {model.share.toFixed(0)}%
                                                </span>
                                            </div>
                                        </div>

                                        <div className="grid grid-cols-2 gap-x-3 gap-y-1 text-xs tabular-nums @lg/models:grid-cols-4 @lg/models:gap-x-3">
                                            <div className="flex items-center gap-1 whitespace-nowrap">
                                                <MessageSquare className="size-3.5 shrink-0 text-chart-1" />
                                                <MetricValue metric={model.count} />
                                            </div>
                                            <div className="flex items-center gap-1 whitespace-nowrap">
                                                <CheckCircle2 className="size-3.5 shrink-0 text-primary" />
                                                <span>{model.rate.toFixed(0)}%</span>
                                            </div>
                                            <div className="flex items-center gap-1 whitespace-nowrap">
                                                <FileText className="size-3.5 shrink-0 text-chart-3" />
                                                <MetricValue metric={model.tokens} />
                                            </div>
                                            <div className="flex items-center gap-1 whitespace-nowrap">
                                                <DollarSign className="size-3.5 shrink-0 text-chart-5" />
                                                <MetricValue metric={model.cost} />
                                            </div>
                                        </div>
                                    </li>
                                ))}
                            </ul>
                        )}
                    </div>
                </section>
            </div>
                </div>
            </div>

            {/* 分享图预览: 锚定在非滚动外层，覆盖整张弹窗卡片 */}
            {preview && (
                <div className="absolute inset-0 z-30 flex flex-col items-center justify-center gap-3 rounded-3xl bg-card/95 p-4 backdrop-blur-sm">
                    <div className="flex min-h-0 flex-1 w-full items-center justify-center">
                        <img
                            src={preview.url}
                            alt=""
                            className="max-h-full max-w-full rounded-2xl border border-border object-contain"
                        />
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                        <button
                            type="button"
                            onClick={handleCopyImage}
                            aria-label={tCommon('copy.label')}
                            title={tCommon('copy.label')}
                            className="flex size-10 items-center justify-center rounded-xl border border-border bg-card text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-95"
                        >
                            <Copy className="size-4" />
                        </button>
                        <button
                            type="button"
                            onClick={handleDownloadImage}
                            aria-label={tCommon('download')}
                            title={tCommon('download')}
                            className="flex size-10 items-center justify-center rounded-xl border border-border bg-card text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-95"
                        >
                            <Download className="size-4" />
                        </button>
                        <button
                            type="button"
                            onClick={() => setPreview(null)}
                            aria-label={tCommon('close')}
                            title={tCommon('close')}
                            className="flex size-10 items-center justify-center rounded-xl border border-border bg-card text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring active:scale-95"
                        >
                            <X className="size-4" />
                        </button>
                    </div>
                </div>
            )}
        </div>
    );
}

function runtimeStatus(key: ChannelKeyRuntime, now: number) {
    if (!key.enabled) return 'disabled';
    if (key.status === 'cooling' && key.cooldown_until <= now) return 'ok';
    return key.status;
}

function ChannelKeyHealthList({ keys, loading, error, retry }: {
    keys: ChannelKeyRuntime[] | undefined;
    loading: boolean;
    error: boolean;
    retry: () => void;
}) {
    const t = useTranslations('channel.stats');
    const resetHealth = useResetKeyHealth();
    const [filter, setFilter] = useState<'all' | 'cooling' | 'invalid' | 'ok'>('all');
    const [search, setSearch] = useState('');
    const [now, setNow] = useState(() => Date.now());
    const lastCooldown = (keys ?? []).reduce((deadline, key) => key.enabled && key.status === 'cooling' ? Math.max(deadline, key.cooldown_until) : deadline, 0);

    useEffect(() => {
        if (!lastCooldown) return;
        let timer = 0;
        const tick = () => {
            const next = Date.now();
            setNow(next);
            if (next >= lastCooldown) window.clearInterval(timer);
        };
        const immediate = window.setTimeout(tick, 0);
        if (Date.now() < lastCooldown) timer = window.setInterval(tick, 1000);
        return () => {
            window.clearTimeout(immediate);
            window.clearInterval(timer);
        };
    }, [lastCooldown]);

    const priority = { invalid: 0, cooling: 1, ok: 2, disabled: 3 };
    const term = (keys?.length ?? 0) > 8 ? search.trim().toLowerCase() : '';
    const visibleKeys = (keys ?? []).filter((key) => (filter === 'all' || runtimeStatus(key, now) === filter)
        && key.name.toLowerCase().includes(term)).sort((a, b) => priority[runtimeStatus(a, now)] - priority[runtimeStatus(b, now)] || a.name.localeCompare(b.name, undefined, { numeric: true }));
    const statusCounts = { all: keys?.length ?? 0, cooling: 0, invalid: 0, ok: 0 };
    for (const key of keys ?? []) {
        const status = runtimeStatus(key, now);
        if (status === 'cooling' || status === 'invalid' || status === 'ok') statusCounts[status] += 1;
    }
    const filterOptions: { value: typeof filter; label: string; count: number; dot?: string }[] = [
        { value: 'all', label: t('keyFilterAll'), count: statusCounts.all },
        { value: 'cooling', label: t('keyFilterCooling'), count: statusCounts.cooling, dot: 'bg-orange-500' },
        { value: 'invalid', label: t('keyInvalid'), count: statusCounts.invalid, dot: 'bg-destructive' },
        { value: 'ok', label: t('keyOk'), count: statusCounts.ok, dot: 'bg-emerald-500' },
    ];

    return (
        <div className="flex min-h-[min(26rem,calc(100vh-13rem))] flex-1 flex-col gap-2 @2xl/stats:min-h-0">
            <div className="flex shrink-0 flex-wrap items-center gap-2">
                <div className="flex flex-wrap items-center gap-0.5 rounded-xl bg-muted/60 p-0.5">
                    {filterOptions.map(({ value, label, count, dot }) => {
                        const active = filter === value;
                        return (
                            <button
                                key={value}
                                type="button"
                                aria-pressed={active}
                                onClick={() => setFilter(value)}
                                className={cn(
                                    'flex h-7 items-center gap-1.5 whitespace-nowrap rounded-lg px-2 text-xs transition-colors',
                                    active ? 'bg-background font-medium text-foreground shadow-xs' : 'text-muted-foreground hover:text-foreground'
                                )}
                            >
                                {dot && <span aria-hidden="true" className={cn('size-1.5 shrink-0 rounded-full', dot, !active && 'opacity-60')} />}
                                <span>{label}</span>
                                <span className={cn(
                                    'min-w-4 rounded-full px-1 py-px text-center text-[10px] leading-none tabular-nums transition-colors',
                                    active ? 'bg-muted text-foreground' : 'bg-background/70 text-muted-foreground'
                                )}>{count}</span>
                            </button>
                        );
                    })}
                </div>
                {(keys?.length ?? 0) > 8 && (
                    <div className="relative min-w-36 flex-1">
                        <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" />
                        <Input value={search} onChange={(event) => setSearch(event.target.value)} placeholder={t('keySearch')} aria-label={t('keySearch')} className="h-8 rounded-xl pl-8 text-xs" />
                    </div>
                )}
            </div>
            <div className="min-h-0 flex-1 space-y-2 overflow-y-auto overscroll-contain rounded-2xl border border-border bg-card p-2">
                {loading ? <p className="py-6 text-center text-xs text-muted-foreground">{t('keyLoading')}</p> : error ? (
                    <div className="flex items-center justify-center gap-2 py-6 text-xs text-muted-foreground">
                        <span>{t('keyLoadFailed')}</span>
                        <Button type="button" variant="secondary" onClick={retry} className="h-7 rounded-lg px-2 text-xs">{t('keyRetry')}</Button>
                    </div>
                ) : visibleKeys.length === 0 ? <p className="py-6 text-center text-xs text-muted-foreground">{t('keyNoMatches')}</p> : visibleKeys.map((key) => {
                    const status = runtimeStatus(key, now);
                    const abnormal = status === 'invalid' || status === 'cooling';
                    const reason = abnormal ? key.reason : undefined;
                    const badgeClass = status === 'invalid' ? 'border-destructive/30 bg-destructive/10 text-destructive-text'
                        : status === 'cooling' ? 'border-orange-500/30 bg-orange-500/10 text-orange-600 dark:text-orange-400'
                        : status === 'disabled' ? 'border-border bg-muted text-muted-foreground'
                        : 'border-border bg-muted/30 text-foreground';
                    return (
                        <div key={key.id} className="flex items-center gap-2 rounded-xl border border-border px-2.5 py-2">
                            <span aria-hidden="true" className={'size-1.5 shrink-0 rounded-full ' + (status === 'invalid' ? 'bg-destructive' : status === 'cooling' ? 'bg-orange-500' : status === 'ok' ? 'bg-emerald-500' : 'bg-muted-foreground/35')} />
                            <div className="min-w-0 flex-1 space-y-0.5">
                                <span className="block truncate text-xs font-medium" title={key.name}>{key.name}</span>
                                <span className="block truncate font-mono text-[10px] text-muted-foreground">{key.masked_key}</span>
                                {reason && (
                                    <Tooltip>
                                        <TooltipTrigger asChild><span tabIndex={0} className="block truncate text-[10px] text-muted-foreground">{reason}</span></TooltipTrigger>
                                        <TooltipContent className="max-w-80 break-words">{reason}</TooltipContent>
                                    </Tooltip>
                                )}
                            </div>
                            <Badge variant="outline" className={'px-1.5 py-0 text-[10px] tabular-nums ' + badgeClass}>
                                {status === 'cooling' ? t('keyCooling', { seconds: Math.max(0, Math.ceil((key.cooldown_until - now) / 1000)) }) : t(status === 'invalid' ? 'keyInvalid' : status === 'disabled' ? 'keyDisabled' : 'keyOk')}
                            </Badge>
                            {abnormal && (
                                <Button
                                    type="button"
                                    variant="ghost"
                                    disabled={resetHealth.isPending}
                                    aria-label={t('keyRestoreNamed', { name: key.name })}
                                    onClick={() => resetHealth.mutate(key.id, {
                                        onSuccess: () => toast.success(t('keyRestored', { name: key.name })),
                                        onError: (failure) => toast.error(t('keyRestoreFailed'), { description: failure.message }),
                                    })}
                                    className="h-7 shrink-0 rounded-lg px-2 text-[11px] text-primary"
                                >
                                    {t('keyRestore')}
                                </Button>
                            )}
                        </div>
                    );
                })}
            </div>
        </div>
    );
}
