import {
    Activity,
    MessageSquare,
    Clock,
    ArrowDownToLine,
    ChartColumnBig,
    Bot,
    ArrowUpFromLine,
    Rewind,
    DollarSign,
    FastForward
} from 'lucide-react';
import { useTranslations } from 'use-intl';
import { useStatsTotal } from '@/api/stats';
import { Button } from '@/components/ui/button';
import { AnimatedNumber } from '@/components/common/AnimatedNumber';

// Total 展示累计的请求, 总量, 输入和输出四组指标卡片。
export function Total() {
    const { data: stats, isError, refetch } = useStatsTotal();
    const t = useTranslations('home.total');
    const tCommon = useTranslations('common');

    const cards = [
        {
            title: t('requestStats'),
            headerIcon: Activity,
            items: [
                { label: t('requestCount'), metric: stats?.request_count, icon: MessageSquare, bgColor: 'bg-primary/10' },
                { label: t('timeConsumed'), metric: stats?.wait_time, icon: Clock, bgColor: 'bg-accent/10' },
            ],
        },
        {
            title: t('totalStats'),
            headerIcon: ChartColumnBig,
            items: [
                { label: t('totalToken'), metric: stats?.total_token, icon: Bot, bgColor: 'bg-chart-1/10' },
                { label: t('totalCost'), metric: stats?.total_cost, icon: DollarSign, bgColor: 'bg-chart-2/10' },
            ],
        },
        {
            title: t('inputStats'),
            headerIcon: ArrowDownToLine,
            items: [
                { label: t('inputTokens'), metric: stats?.input_token, icon: Rewind, bgColor: 'bg-chart-3/10' },
                { label: t('inputCost'), metric: stats?.input_cost, icon: DollarSign, bgColor: 'bg-chart-3/10' },
            ],
        },
        {
            title: t('outputStats'),
            headerIcon: ArrowUpFromLine,
            items: [
                { label: t('outputTokens'), metric: stats?.output_token, icon: FastForward, bgColor: 'bg-chart-4/10' },
                { label: t('outputCost'), metric: stats?.output_cost, icon: DollarSign, bgColor: 'bg-chart-4/10' },
            ],
        },
    ];

    if (isError && !stats) {
        return (
            <div className="flex items-center justify-between gap-3 rounded-3xl border border-border bg-card px-5 py-4 text-card-foreground">
                <p className="text-sm text-destructive-text">{tCommon('loadFailed')}</p>
                <Button type="button" variant="outline" size="sm" className="h-8 rounded-xl text-xs" onClick={() => void refetch()}>
                    {tCommon('retry')}
                </Button>
            </div>
        );
    }

    return (
        <div className="grid grid-cols-1 @xl/home:grid-cols-2 @5xl/home:grid-cols-4 gap-4">
            {cards.map((card) => (
                <section
                    key={card.title}
                    className="rounded-3xl bg-card border-border border p-4 @5xl/home:p-5 text-card-foreground flex flex-row items-center gap-3 @5xl/home:gap-4"
                >
                    <div className="flex flex-col items-center justify-center gap-3 border-r border-border/50 pr-3 @5xl/home:pr-4 py-1 self-stretch">
                        <card.headerIcon className="w-4 h-4 shrink-0" />
                        <h3 className="font-medium text-sm [writing-mode:vertical-lr]">{card.title}</h3>
                    </div>

                    <div className="flex flex-col gap-3.5 flex-1 min-w-0">
                        {card.items.map((item) => (
                            <div key={item.label} className="flex items-center gap-2.5 min-w-0">
                                <div className={`w-9 h-9 @5xl/home:w-10 @5xl/home:h-10 rounded-xl flex items-center justify-center shrink-0 text-primary ${item.bgColor}`}>
                                    <item.icon className="w-4 h-4 @5xl/home:w-5 @5xl/home:h-5" />
                                </div>
                                <div className="flex flex-col min-w-0 flex-1">
                                    <span className="truncate text-xs text-muted-foreground">{item.label}</span>
                                    <div className="flex flex-wrap items-baseline gap-x-1">
                                        <span className="text-lg font-medium tabular-nums @5xl/home:text-xl">
                                            <AnimatedNumber value={item.metric?.formatted.value} />
                                        </span>
                                        {/* 计数在千位以下 unit 为空串, 空 span 仍是 flex 项, 会多出 gap-1 的间距。 */}
                                        {item.metric?.formatted.unit && (
                                            <span className="text-xs text-muted-foreground @5xl/home:text-sm">{item.metric.formatted.unit}</span>
                                        )}
                                    </div>
                                </div>
                            </div>
                        ))}
                    </div>
                </section>
            ))}
        </div>
    );
}
