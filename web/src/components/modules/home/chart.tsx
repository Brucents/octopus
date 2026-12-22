import { Fragment, useEffect, useId, useMemo, useState } from 'react';
import { Loader2 } from 'lucide-react';
import { Area, AreaChart, CartesianGrid, XAxis, YAxis } from 'recharts';
import { useTranslations } from 'use-intl';
import { useStatsDaily, useStatsHourly, type StatsMetricsFormatted } from '@/api/stats';
import { Button } from '@/components/ui/button';
import { ChartContainer, ChartTooltip, ChartTooltipContent } from '@/components/ui/chart';
import { AnimatedNumber } from '@/components/common/AnimatedNumber';
import { formatCount, formatMoney } from '@/lib/utils';
import { useTheme } from '@/provider/theme';
import { useHomeViewStore, type MetricKey } from './store';
import { MetricTabs } from './metric-tabs';

function readChartColor(metricType: MetricKey): string {
    if (typeof document === 'undefined') return '';
    return getComputedStyle(document.documentElement)
        .getPropertyValue(metricType === 'cost' ? '--chart-1' : metricType === 'count' ? '--chart-2' : '--chart-3')
        .trim();
}

function formatTooltipMetricValue(raw: number, metricType: MetricKey): string {
    if (metricType === 'cost') {
        if (raw === 0) return '$0';
        if (Math.abs(raw) < 0.01) {
            return `$${raw.toFixed(6).replace(/0+$/, '').replace(/\.$/, '')}`;
        }
        const formatted = formatMoney(raw);
        return `${formatted.formatted.value}${formatted.formatted.unit}`;
    }
    if (Math.abs(raw) < 1000) {
        return raw.toLocaleString();
    }
    const formatted = formatCount(raw);
    return `${formatted.formatted.value}${formatted.formatted.unit}`;
}

// 趋势图上的一个点。小时与每日两种粒度只用到这三项, 且两者取值方式一致, 故统一成同一形状。
interface ChartPoint {
    label: string; // 横轴刻度, 小时粒度为 H:00, 每日粒度为 MM/DD。
    stat: Pick<StatsMetricsFormatted, 'request_count' | 'total_cost' | 'total_token'>;
}

// StatsChart 展示选定指标在选定周期内的趋势, 并汇总该周期的请求, 金额和词元。
export function StatsChart() {
    const dailyQuery = useStatsDaily();
    const hourlyQuery = useStatsHourly();
    const statsDaily = dailyQuery.data;
    const statsHourly = hourlyQuery.data;
    const t = useTranslations('home.chart');
    const tMetric = useTranslations('home.metric');
    const tCommon = useTranslations('common');
    // 订阅解析后的主题：ThemeProvider 在 useLayoutEffect 切换 .dark，随后本组件在 useEffect 读取最新计算色值。
    const { resolvedTheme } = useTheme();
    // 屏内图表与分享舞台副本同时存在, 渐变 id 需唯一, 避免 url(#id) 指向另一份 defs。
    const gradientId = `fillMetric-${useId().replace(/[^a-zA-Z0-9]/g, '')}`;

    const metricType = useHomeViewStore((state) => state.chartMetricType);
    const setMetricType = useHomeViewStore((state) => state.setChartMetricType);
    const period = useHomeViewStore((state) => state.chartPeriod);
    const setPeriod = useHomeViewStore((state) => state.setChartPeriod);
    const [chartColor, setChartColor] = useState(() => readChartColor(metricType));

    useEffect(() => {
        const frame = window.requestAnimationFrame(() => {
            setChartColor(readChartColor(metricType));
        });
        return () => window.cancelAnimationFrame(frame);
    }, [resolvedTheme, metricType]);

    const activeQuery = period === '1' ? hourlyQuery : dailyQuery;
    const hasSourceData = period === '1' ? statsHourly !== undefined : statsDaily !== undefined;

    // 今天取小时粒度, 其余取最近 N 天; 两种粒度的统计字段同名, 后续处理不再分支。
    const source = useMemo<ChartPoint[]>(() => {
        if (period === '1') {
            return (statsHourly ?? []).map((stat) => ({ label: `${stat.hour}:00`, stat }));
        }
        return (statsDaily ?? [])
            .slice(-Number(period))
            .map((stat) => ({ label: `${stat.date.slice(4, 6)}/${stat.date.slice(6, 8)}`, stat }));
    }, [statsDaily, statsHourly, period]);

    // 图表从首个有请求的点前一个开始, 避免开头一长段零值; 汇总仍按整个周期统计。
    const firstUsage = source.findIndex((item) => item.stat.request_count.raw > 0);
    const metricField = metricType === 'cost' ? 'total_cost' : metricType === 'count' ? 'request_count' : 'total_token';
    const chartData = source
        .slice(firstUsage === -1 ? Math.max(source.length - 1, 0) : Math.max(firstUsage - 1, 0))
        .map((item) => ({ date: item.label, value: item.stat[metricField].raw }));

    const periodLabel = { '1': t('period.today'), '7': t('period.last7Days'), '30': t('period.last30Days') }[period];
    const summary = [
        { label: t('totalRequests'), metric: formatCount(source.reduce((sum, item) => sum + item.stat.request_count.raw, 0)) },
        { label: t('totalCost'), metric: formatMoney(source.reduce((sum, item) => sum + item.stat.total_cost.raw, 0)) },
        { label: t('totalTokens'), metric: formatCount(source.reduce((sum, item) => sum + item.stat.total_token.raw, 0)) },
    ];

    return (
        <div className="rounded-3xl bg-card border-border border pt-2 pb-0 text-card-foreground">
            <div className="px-4 pb-2 space-y-2">
                <div className="flex justify-between items-center">
                    <h3 className="font-semibold text-base">{t('title')}</h3>
                    <MetricTabs value={metricType} onChange={setMetricType} />
                </div>

                <div className="flex flex-wrap items-start justify-between gap-3">
                    <div className="flex flex-wrap gap-2 text-sm">
                        {summary.map(({ label, metric }, index) => (
                            <Fragment key={label}>
                                {index > 0 && <div className="w-px bg-border self-stretch" />}
                                <div>
                                    <div className="text-xs text-muted-foreground">{label}</div>
                                    <div className="text-xl font-semibold">
                                        <AnimatedNumber value={metric.formatted.value} />
                                        <span className="ml-0.5 text-sm text-muted-foreground">{metric.formatted.unit}</span>
                                    </div>
                                </div>
                            </Fragment>
                        ))}
                    </div>
                    <button
                        type="button"
                        onClick={() => setPeriod(period === '1' ? '7' : period === '7' ? '30' : '1')}
                        className="flex flex-col rounded-xl border border-border/60 bg-muted/30 px-2.5 py-1 text-left text-sm transition-colors hover:bg-muted/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                    >
                        <span className="text-xs text-muted-foreground">{t('timePeriod')}</span>
                        <span className="text-base font-semibold">{periodLabel}</span>
                    </button>
                </div>
            </div>

            {activeQuery.isLoading && !hasSourceData ? (
                <div role="status" className="flex h-40 items-center justify-center gap-2 text-xs text-muted-foreground">
                    <Loader2 className="size-4 animate-spin" />
                    <span>{tCommon('loading')}</span>
                </div>
            ) : activeQuery.isError && !hasSourceData ? (
                <div className="flex h-40 flex-col items-center justify-center gap-2 px-4 text-center">
                    <p className="text-xs text-destructive-text">{tCommon('loadFailed')}</p>
                    <Button type="button" variant="outline" size="sm" className="h-7 rounded-lg text-xs" onClick={() => void activeQuery.refetch()}>
                        {tCommon('retry')}
                    </Button>
                </div>
            ) : (
                <ChartContainer config={{ value: { label: tMetric(metricType) } }} className="h-40 w-full">
                    <AreaChart accessibilityLayer data={chartData}>
                        <defs>
                            {/* 停靠点取实际色值而非 var(): snapdom 不解析 defs 内的 var(), 截图会落回黑色。 */}
                            <linearGradient id={gradientId} x1="0" y1="0" x2="0" y2="1">
                                <stop offset="5%" stopColor={chartColor} stopOpacity={1.0} />
                                <stop offset="95%" stopColor={chartColor} stopOpacity={0.1} />
                            </linearGradient>
                        </defs>
                        <CartesianGrid strokeDasharray="3 3" vertical={false} />
                        <XAxis dataKey="date" tickLine={false} axisLine={false} />
                        <YAxis
                            tickLine={false}
                            axisLine={false}
                            tickFormatter={(value) => {
                                const formatted = metricType === 'cost' ? formatMoney(value) : formatCount(value);
                                return `${formatted.formatted.value}${formatted.formatted.unit}`;
                            }}
                        />
                        <ChartTooltip
                            cursor={false}
                            content={
                                <ChartTooltipContent
                                    indicator="line"
                                    formatter={(value) => {
                                        const numericValue = typeof value === 'number' ? value : Number(value);
                                        return (
                                            <div className="flex flex-1 items-center justify-between gap-3 leading-none">
                                                <div className="flex items-center gap-1.5">
                                                    <span
                                                        aria-hidden="true"
                                                        className="h-3 w-1 shrink-0 rounded-[2px]"
                                                        style={{ backgroundColor: chartColor }}
                                                    />
                                                    <span className="text-muted-foreground">{tMetric(metricType)}</span>
                                                </div>
                                                <span className="font-mono font-medium text-foreground tabular-nums">
                                                    {Number.isFinite(numericValue)
                                                        ? formatTooltipMetricValue(numericValue, metricType)
                                                        : String(value)}
                                                </span>
                                            </div>
                                        );
                                    }}
                                />
                            }
                        />
                        <Area type="monotone" dataKey="value" stroke={chartColor} fill={`url(#${gradientId})`} />
                    </AreaChart>
                </ChartContainer>
            )}
        </div>
    );
}
