import { memo, useEffect, useMemo, useState } from 'react';
import {
    AlertCircle,
    AlertTriangle,
    ArrowDownToLine,
    ArrowRight,
    ArrowUpFromLine,
    Brain,
    CheckCircle2,
    ChevronsDownUp,
    ChevronsUpDown,
    Clock,
    Cpu,
    Database,
    DollarSign,
    Gauge,
    History,
    KeyRound,
    Loader2,
    Percent,
    ShieldAlert,
    Square,
    Zap,
} from 'lucide-react';
import { useTranslations } from 'use-intl';
import JsonView from '@uiw/react-json-view';
import { githubDarkTheme } from '@uiw/react-json-view/githubDark';
import { githubLightTheme } from '@uiw/react-json-view/githubLight';
import { useTheme } from '@/provider/theme';
import {
    type AttemptRecord,
    type GroupRouteMode,
    type RelayLogOverview,
    type RouteSource,
    useLogAttempts,
    useLogRequestBody,
    useLogResponseBody,
    useStopRequest,
} from '@/api/log';
import { useGroup, useUpdateGroup } from '@/api/group';
import { Protocol } from '@/api/channel';
import { getModelIcon } from '@/lib/model-icons';
import { Badge } from '@/components/ui/badge';
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { cn } from '@/lib/utils';
import { CopyIconButton } from '@/components/common/CopyButton';
import { toast } from 'sonner';
import { MemberStatus } from '@/components/modules/group/MemberStatus';
import { PoolHealthBadge } from '@/components/modules/group/KeyHealthPopover';
import { aggregateMembers, getMemberRuntimeState, getNodeRuntimeStats } from '@/components/modules/group/utils';
import {
    MorphingDialog,
    MorphingDialogTrigger,
    MorphingDialogContainer,
    MorphingDialogContent,
    MorphingDialogClose,
    MorphingDialogTitle,
    MorphingDialogDescription,
    useMorphingDialog,
} from '@/components/ui/morphing-dialog';

// formatTime 将后端 RFC3339 时间转换为本地时分秒。
function formatTime(value: string) {
    const date = new Date(value);
    if (Number.isNaN(date.getTime()) || date.getUTCFullYear() === 1) return '--';
    return date.toLocaleTimeString(undefined, {
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        hour12: false,
    });
}

// formatMilliseconds 将毫秒转换为以秒为单位的耗时文本。
function formatMilliseconds(value: number) {
    return `${(Math.max(0, value) / 1000).toFixed(2)}s`;
}

// formatRoundStartedAt 将服务端轮次开始时间格式化为本地时分秒.毫秒, 各部分固定补零。
function formatRoundStartedAt(value: string) {
    const date = new Date(value);
    if (Number.isNaN(date.getTime()) || date.getUTCFullYear() === 1) return '--:--:--.---';
    return `${date.toLocaleTimeString(undefined, {
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        hour12: false,
    })}.${String(date.getMilliseconds()).padStart(3, '0')}`;
}

// PROTOCOL_LABELS 是协议位值对应的界面标识, 与渠道页和分组页的授权标签同一套词。
const PROTOCOL_LABELS: Record<number, string> = {
    [Protocol.OpenAIChatCompletion]: 'Chat',
    [Protocol.OpenAIResponse]: 'Response',
    [Protocol.AnthropicMessage]: 'Message',
};

function formatWaitReason(reason: string | undefined, t: ReturnType<typeof useTranslations<'log.card'>>): string {
    switch (reason) {
        case 'manual_unselected':
            return t('waitingChannelSelection');
        case 'all_nodes_circuit_open':
            return t('waitAllNodesCircuitOpen');
        case 'retry_backoff':
            return t('waitRetryBackoff');
        case 'group_missing':
            return t('waitGroupMissing');
        case 'no_available_member':
            return t('waitNoAvailableMember');
        default:
            return t('waitingResponse');
    }
}

function formatCancelReason(reason: string | undefined, t: ReturnType<typeof useTranslations<'log.card'>>): string {
    switch (reason) {
        case 'admin_cancel':
            return t('cancelAdmin');
        case 'admin_interrupt':
            return t('cancelAdminInterrupt');
        case 'upstream_timeout':
            return t('cancelUpstreamTimeout');
        case 'client_disconnect':
            return t('cancelClientDisconnect');
        default:
            return reason ?? '';
    }
}

function formatGroupModeBadge(
    mode: GroupRouteMode | undefined,
    t: ReturnType<typeof useTranslations<'log.card'>>,
): { label: string; className: string } | null {
    if (mode === 'manual') {
        return {
            label: t('modeManual'),
            className: 'border-border/70 bg-muted/60 text-muted-foreground',
        };
    }
    if (mode === 'failover') {
        return {
            label: t('modeFailover'),
            className: 'border-primary/25 bg-primary/10 text-primary',
        };
    }
    return null;
}

function formatRouteSourceBadge(
    source: RouteSource | undefined,
    isProbeFallback: boolean | undefined,
    includePrimary: boolean,
    t: ReturnType<typeof useTranslations<'log.card'>>,
): { label: string; className: string } | null {
    const resolved = source ?? (isProbeFallback ? 'probe' : undefined);
    switch (resolved) {
        case 'failover':
            return {
                label: t('routeSourceFailover'),
                className: 'border-orange-500/30 bg-orange-500/10 text-orange-600 dark:text-orange-400',
            };
        case 'affinity':
            return {
                label: t('routeSourceAffinity'),
                className: 'border-sky-500/30 bg-sky-500/10 text-sky-600 dark:text-sky-400',
            };
        case 'probe':
            return {
                label: t('routeSourceProbe'),
                className: 'border-cyan-500/30 bg-cyan-500/10 text-cyan-600 dark:text-cyan-400',
            };
        case 'primary':
            if (!includePrimary) return null;
            return {
                label: t('routeSourcePrimary'),
                className: 'border-border/70 bg-muted/50 text-muted-foreground',
            };
        default:
            return null;
    }
}

function formatRouteAction(attempt: AttemptRecord, t: ReturnType<typeof useTranslations<'log.card'>>): { label: string; tone: 'red' | 'orange' | 'green' | 'muted' } | null {
    if (attempt.status === 'success') return { label: t('attemptSuccess'), tone: 'green' };
    if (attempt.status === 'interrupted') return { label: t('attemptInterrupted'), tone: 'muted' };
    if (attempt.status === 'canceled') return { label: formatCancelReason(attempt.cancel_reason, t) || t('attemptCanceled'), tone: 'muted' };
    switch (attempt.route_action) {
        case 'circuit_open':
            return { label: t('actionCircuitOpen'), tone: 'red' };
        case 'probe_failed':
            return { label: t('actionProbeFailed'), tone: 'red' };
        case 'failover_next_node':
            return { label: t('actionFailover'), tone: 'orange' };
        case 'manual_retry_backoff':
            return { label: t('actionManualRetryBackoff'), tone: 'orange' };
        case 'retry_same_node':
            return { label: t('actionRetrySameNode'), tone: 'orange' };
        case 'ignored':
            return { label: t('actionIgnored'), tone: 'muted' };
        default:
            if (attempt.status === 'failed') return { label: t('attemptFailed'), tone: 'red' };
            return null;
    }
}

function formatFailurePhase(phase: string | undefined, t: ReturnType<typeof useTranslations<'log.card'>>): string {
    switch (phase) {
        case undefined:
        case '':
        case 'upstream_request':
        case 'canceled':
        case 'interrupted':
            return '';
        case 'prepare_request':
            return t('phasePrepareRequest');
        case 'build_outbound':
            return t('phaseBuildOutbound');
        case 'downstream_write':
            return t('phaseDownstreamWrite');
        case 'stream_midway':
            return t('phaseStreamMidway');
        case 'panic':
            return t('phasePanic');
        default:
            return phase;
    }
}

function formatFailureClass(failureClass: string | undefined, t: ReturnType<typeof useTranslations<'log.card'>>): string {
    switch (failureClass) {
        case 'key_invalid':
            return t('failureClassKeyInvalid');
        case 'key_cooldown':
            return t('failureClassKeyCooldown');
        case 'grant_cooldown':
            return t('failureClassGrantCooldown');
        case 'node':
            return t('failureClassNode');
        case 'other':
            return t('failureClassOther');
        default:
            return failureClass || '';
    }
}

function formatAttemptDecisionReason(
    reason: string | undefined,
    t: ReturnType<typeof useTranslations<'log.card'>>,
    healthT: ReturnType<typeof useTranslations<'log.health'>>,
): string {
    switch (reason) {
        case 'node_attempts_exhausted':
            return healthT('reasons.nodeAttemptsExhausted');
        case 'no_healthy_credentials':
            return healthT('reasons.noHealthyCredentials');
        case 'distinct_key_failures':
            return healthT('reasons.distinctKeyFailures');
        case 'probe_failed':
            return healthT('reasons.probeFailed');
        case 'grant_access_error':
            return healthT('reasons.grantAccessError');
        case 'manual_attempts_exhausted':
            return t('reasonManualAttemptsExhausted');
        case 'non_node_error_failover':
            return t('reasonNonNodeErrorFailover');
        case 'key_invalid_switch_key':
        case 'key_cooling_switch_key':
            return t('reasonSwitchKey');
        case 'retry_within_budget':
            return t('reasonRetryWithinBudget');
        case 'admin_interrupt':
            return t('cancelAdminInterrupt');
        default:
            return reason || '';
    }
}

function formatAttemptDiagnostics(
    attempt: AttemptRecord,
    t: ReturnType<typeof useTranslations<'log.card'>>,
    healthT: ReturnType<typeof useTranslations<'log.health'>>,
): { parts: string[]; rawTitle: string } {
    const parts: string[] = [];
    const phaseLabel = formatFailurePhase(attempt.failure_phase, t);
    const classLabel = formatFailureClass(attempt.failure_class, t);
    const reasonLabel = formatAttemptDecisionReason(attempt.decision_reason, t, healthT);

    if (phaseLabel) parts.push(phaseLabel);
    if (classLabel) parts.push(classLabel);
    if (reasonLabel) parts.push(reasonLabel);

    const hasDiagnostics = parts.length > 0 || Boolean(attempt.attempts_used);
    if (hasDiagnostics && attempt.dispatch_cycle > 1) {
        parts.push(t('dispatchCycleMeta', { cycle: attempt.dispatch_cycle }));
    }
    if (attempt.attempts_used) {
        parts.push(t('attemptBudgetMeta', {
            used: attempt.attempts_used,
            limit: attempt.attempt_budget || attempt.attempts_used,
        }));
    }

    const rawTitle = [
        attempt.failure_phase,
        attempt.failure_class,
        attempt.decision_reason,
        attempt.dispatch_cycle > 1 ? `cycle=${attempt.dispatch_cycle}` : '',
        attempt.attempts_used ? `${attempt.attempts_used}/${attempt.attempt_budget || attempt.attempts_used}` : '',
    ].filter(Boolean).join(' · ');

    return { parts, rawTitle };
}

// LogMetrics 渲染时间、API Key、耗时、费用和 Token 指标; 卡片与弹窗底部共用同一组结构化条目。
function LogMetrics({ log, now }: { log: RelayLogOverview; now: number }) {
    const cachedTokens = log.usage.prompt_tokens_details?.cached_tokens ?? 0;
    const writeCachedTokens = log.usage.prompt_tokens_details?.write_cached_tokens ?? 0;
    // 普通输入 Token 与后端计费口径对齐：扣除缓存读取与缓存写入，避免重复计算。
    const normalPromptTokens = Math.max(0, log.usage.prompt_tokens - cachedTokens - writeCachedTokens);
    const cacheRate = log.usage.prompt_tokens > 0 ? Math.round((cachedTokens / log.usage.prompt_tokens) * 100) : 0;
    const requestActive = log.status === 'running' || log.status === 'committed';
    // 主耗时始终展示端到端总耗时，避免隐藏重试与退避成本。
    const totalMs = requestActive
        ? Math.max(0, now - new Date(log.started_at).getTime())
        : log.duration / 1_000_000;
    const responseMs = (log.stream_duration || log.response_duration) / 1_000_000;
    const duration = formatMilliseconds(totalMs);
    const firstToken = log.first_token_duration > 0 ? formatMilliseconds(log.first_token_duration / 1_000_000) : '-';
    const eventCount = log.output_events ?? log.output_chars ?? 0;
    const outputCount = requestActive ? eventCount : log.usage.completion_tokens;
    const outputSpeed = responseMs > 0 ? outputCount / (responseMs / 1000) : 0;
    const outputSpeedUnit = requestActive ? 'ev/s' : 't/s';
    const metrics = [
        { key: 'time', Icon: Clock, iconClassName: 'size-3.5 shrink-0 text-primary', value: formatTime(log.started_at) },
        { key: 'apiKey', Icon: KeyRound, iconClassName: 'size-3.5 shrink-0 text-orange-500', value: log.api_key_name || '-', title: log.api_key_name || '-' },
        { key: 'firstToken', Icon: Zap, iconClassName: 'size-3.5 shrink-0 text-amber-500', value: firstToken },
        {
            key: 'duration',
            Icon: Cpu,
            iconClassName: 'size-3.5 shrink-0 text-blue-500',
            value: duration,
            title: responseMs > 0 && !requestActive ? `Total: ${duration} · Upstream: ${formatMilliseconds(responseMs)}` : duration,
        },
        { key: 'prompt', Icon: ArrowDownToLine, iconClassName: 'size-3.5 shrink-0 text-green-500', value: normalPromptTokens.toLocaleString() },
        { key: 'cached', Icon: Database, iconClassName: 'size-3.5 shrink-0 text-cyan-500', value: `${cachedTokens.toLocaleString()}` },
        { key: 'cacheRate', Icon: Percent, iconClassName: 'size-3.5 shrink-0 text-teal-500', value: `${cacheRate}%` },
        { key: 'completion', Icon: ArrowUpFromLine, iconClassName: 'size-3.5 shrink-0 text-purple-500', value: outputCount.toLocaleString() },
        { key: 'cacheWrite', Icon: Database, iconClassName: 'size-3.5 shrink-0 text-orange-500', value: writeCachedTokens.toLocaleString() },
        { key: 'speed', Icon: Gauge, iconClassName: 'size-3.5 shrink-0 text-sky-500', value: outputSpeed > 0 ? `${outputSpeed.toFixed(0)}${outputSpeedUnit}` : '-' },
        { key: 'cost', Icon: DollarSign, iconClassName: 'size-3.5 shrink-0 text-emerald-500', value: log.cost.toFixed(6), title: `$${log.cost.toFixed(6)}` },
    ];

    return metrics.map((metric) => (
        <div
            key={metric.key}
            title={metric.title ?? metric.value}
            className="flex min-w-0 items-center gap-1.5"
        >
            <metric.Icon className={metric.iconClassName} />
            <span className="min-w-0 truncate tabular-nums">{metric.value}</span>
        </div>
    ));
}

type ParsedJsonPayload =
    | { isJson: true; data: object }
    | { isJson: false; data: string };

const DATA_BASE64_PATTERN = /data:([a-zA-Z0-9.+/-]+)?(?:;[^,;\s"']*)?;base64,([A-Za-z0-9+/=_-]{256,})/gi;
const NAMED_BASE64_PATTERN = /("(?:b64_json|data|file_data)"\s*:\s*")([A-Za-z0-9+/=_-]{1024,})("?)/gi;

function formatPayloadBytes(bytes: number): string {
    if (bytes >= 1 << 20) return `${(bytes / (1 << 20)).toFixed(1)} MiB`;
    if (bytes >= 1 << 10) return `${(bytes / (1 << 10)).toFixed(1)} KiB`;
    return `${bytes} B`;
}

// foldPlainTextBase64 在纯文本降级视图中折叠内嵌的超长 base64 片段，避免刷屏与渲染卡顿。
function foldPlainTextBase64(text: string): string {
    return text
        .replace(DATA_BASE64_PATTERN, (full, mime?: string) => {
            const label = mime ? `data:${mime};base64` : 'data:base64';
            return `[omitted ${label}, ${formatPayloadBytes(full.length)}]`;
        })
        .replace(NAMED_BASE64_PATTERN, (_full, prefix: string, payload: string, suffix: string) =>
            `${prefix}[omitted base64, ${formatPayloadBytes(payload.length)}]${suffix}`,
        );
}

// parsePayloadContent 判断正文是否可作为对象/数组交由 JSON 折叠视图展示。
function parsePayloadContent(content: string | object | undefined): ParsedJsonPayload | null {
    if (content === undefined || content === '') return null;
    if (typeof content !== 'string') return { isJson: true, data: content };
    try {
        const value: unknown = JSON.parse(content);
        if (typeof value === 'object' && value !== null) {
            return { isJson: true, data: value };
        }
        return { isJson: false, data: content };
    } catch {
        return { isJson: false, data: content };
    }
}

// JsonContent 渲染请求或响应正文, 能解析为 JSON 时默认全展开展示（沿用原有视图，并支持按需折叠深层节点）, 否则按折叠 base64 后的纯文本展示。
function JsonContent({
    content,
    parsed: externalParsed,
    fallbackText,
    expanded = true,
    viewKey = 0,
}: {
    content?: string | object;
    parsed?: ParsedJsonPayload | null;
    fallbackText: string;
    expanded?: boolean;
    viewKey?: number;
}) {
    const { resolvedTheme } = useTheme();

    const parsed = useMemo(
        () => (externalParsed !== undefined ? externalParsed : parsePayloadContent(content)),
        [content, externalParsed],
    );

    const plainText = useMemo(
        () => (parsed && !parsed.isJson ? foldPlainTextBase64(parsed.data) : ''),
        [parsed],
    );

    if (!parsed) {
        return (
            <pre className="p-4 text-xs text-muted-foreground whitespace-pre-wrap wrap-break-word leading-relaxed">
                {fallbackText}
            </pre>
        );
    }

    if (!parsed.isJson) {
        return (
            <pre className="p-4 text-xs text-muted-foreground whitespace-pre-wrap wrap-break-word font-mono leading-relaxed animate-in fade-in duration-200">
                {plainText}
            </pre>
        );
    }

    return (
        <div className="p-4 animate-in fade-in duration-200">
            <JsonView
                key={viewKey}
                value={parsed.data}
                style={{
                    ...(resolvedTheme === 'dark' ? githubDarkTheme : githubLightTheme),
                    fontSize: '12px',
                    fontFamily: 'ui-monospace, SFMono-Regular, "SF Mono", Menlo, Consolas, monospace',
                    backgroundColor: 'transparent',
                }}
                displayDataTypes={false}
                displayObjectSize={false}
                collapsed={expanded ? false : 2}
            />
        </div>
    );
}

// LogDetail 渲染日志详情弹窗内容, 仅在弹窗打开期间挂载, 所有尝试轨迹均直接由服务端拉取。
function LogDetail({ log, now }: { log: RelayLogOverview; now: number }) {
    const t = useTranslations('log.card');
    const healthT = useTranslations('log.health');
    const statusT = useTranslations('log.status');
    const tCommon = useTranslations('common');
    const [leftTab, setLeftTab] = useState<'request' | 'group'>('group');
    const [rightTab, setRightTab] = useState<'response' | 'attempts'>(() =>
        log.status === 'running' || ((log.status === 'failed' || log.status === 'canceled') && !log.has_response_body)
            ? 'attempts'
            : 'response'
    );
    const [detailReady, setDetailReady] = useState(false);
    const [switchingItemId, setSwitchingItemId] = useState<number | null>(null);
    const [requestExpanded, setRequestExpanded] = useState(true);
    const [requestViewKey, setRequestViewKey] = useState(0);
    const [responseExpanded, setResponseExpanded] = useState(true);
    const [responseViewKey, setResponseViewKey] = useState(0);

    const requestBody = useLogRequestBody(log.request_id, detailReady && leftTab === 'request');
    const canFetchResponseBody = detailReady && rightTab === 'response'
        && (log.status === 'success' || log.has_response_body);
    const responseBody = useLogResponseBody(log.request_id, log.detail_revision, canFetchResponseBody);
    const parsedRequestBody = useMemo(
        () => (requestBody.data?.status === 'evicted' ? null : parsePayloadContent(requestBody.data?.content)),
        [requestBody.data?.content, requestBody.data?.status],
    );
    const parsedResponseBody = useMemo(
        () => (responseBody.data?.status === 'evicted' ? null : parsePayloadContent(responseBody.data?.content)),
        [responseBody.data?.content, responseBody.data?.status],
    );
    const attemptsQuery = useLogAttempts(log.request_id, log.detail_revision, detailReady && rightTab === 'attempts');
    const groupQuery = useGroup(log.group_id, detailReady, detailReady);
    const activeGroup = groupQuery.data;
    const updateActiveItem = useUpdateGroup();
    const stopRequest = useStopRequest();

    const actualModel = log.target_model || log.model;
    const { Icon, className: iconClassName } = getModelIcon(actualModel);
    const groupModeBadge = formatGroupModeBadge(log.group_mode, t);
    const routeSourceBadge = formatRouteSourceBadge(log.route_source, false, false, t);
    const errorText = log.error ?? '';
    const requestFailed = log.status === 'failed' || log.status === 'canceled';
    const responseCommitted = log.status === 'committed';
    const requestActive = log.status === 'running' || responseCommitted;
    const isWaitingForSelection = log.status === 'running' && !log.sending && (
        log.wait_reason === 'manual_unselected'
        || (activeGroup?.mode === 'manual' && activeGroup.runtime.current_model_id === 0)
    );
    const cachedTokens = log.usage.prompt_tokens_details?.cached_tokens ?? 0;
    const writeCachedTokens = log.usage.prompt_tokens_details?.write_cached_tokens ?? 0;
    const normalPromptTokens = Math.max(0, log.usage.prompt_tokens - cachedTokens - writeCachedTokens);

    useEffect(() => {
        const timer = window.setTimeout(() => setDetailReady(true), 350);
        return () => window.clearTimeout(timer);
    }, []);

    const attempts = useMemo(() => {
        const list = attemptsQuery.data?.attempts ?? [];
        return [...list].reverse();
    }, [attemptsQuery.data]);

    const omittedCount = attemptsQuery.data?.omitted_count ?? 0;

    return (
        <MorphingDialogContent className="relative w-[calc(100vw-2rem)] md:w-[82vw] bg-card text-card-foreground px-4 py-4 md:px-6 rounded-3xl h-[calc(100dvh-2rem)] flex flex-col overflow-hidden">
            <MorphingDialogClose aria-label={tCommon('close')} className="top-4 right-5 text-muted-foreground hover:text-foreground transition-colors" />
            <MorphingDialogTitle className="flex flex-wrap items-center gap-2 mb-3 text-sm pr-8">
                <span className="flex min-w-0 items-center gap-2 w-full md:w-auto">
                    <Icon aria-hidden="true" className={cn('hidden shrink-0 md:block', iconClassName)} width={28} height={28} />
                    <span className="shrink-0 text-xs text-muted-foreground/70"><span className="md:hidden">{PROTOCOL_LABELS[log.protocol]?.charAt(0) ?? '-'}</span><span className="hidden md:inline">{PROTOCOL_LABELS[log.protocol] ?? '-'}</span></span>
                    <span className="min-w-0 truncate font-semibold text-card-foreground">{log.model || t('unknownModel')}</span>
                    {groupModeBadge && (
                        <Badge variant="outline" className={cn('shrink-0 px-1.5 py-0 text-[11px] font-medium', groupModeBadge.className)}>
                            {groupModeBadge.label}
                        </Badge>
                    )}
                    {log.reasoning_effort && (
                        <Badge variant="outline" className="max-w-32 bg-violet-500/10 px-1.5 py-0 text-xs text-violet-700 dark:text-violet-300">
                            <Brain aria-hidden="true" />
                            <span className="truncate">{log.reasoning_effort}</span>
                        </Badge>
                    )}
                    {requestActive
                        ? <Loader2 className={cn('size-3.5 shrink-0 animate-spin', log.status === 'committed' ? 'text-green-500' : log.failed_attempt_count > 0 ? 'text-destructive-text' : 'text-muted-foreground/50')} />
                        : <ArrowRight className="size-3.5 shrink-0 text-muted-foreground/50" />}
                </span>
                <span className="flex min-w-0 items-center gap-2 w-full md:w-auto">
                    <span className="shrink-0 text-xs text-muted-foreground/70"><span className="md:hidden">{PROTOCOL_LABELS[log.target_protocol]?.charAt(0) ?? '-'}</span><span className="hidden md:inline">{PROTOCOL_LABELS[log.target_protocol] ?? '-'}</span></span>
                    <Badge
                        variant="secondary"
                        className="shrink-0 border border-border/60 text-xs px-1.5 py-0"
                    >
                        {log.target_channel_key || '-'}
                    </Badge>
                    <span className="min-w-0 truncate text-muted-foreground" title={actualModel}>{actualModel}</span>
                    {routeSourceBadge && (
                        <Badge variant="outline" className={cn('shrink-0 px-1.5 py-0 text-[11px] font-medium', routeSourceBadge.className)}>
                            {routeSourceBadge.label}
                        </Badge>
                    )}
                    {log.failed_attempt_count > 0 && log.status === 'success' && (
                        <Badge variant="outline" className="shrink-0 border-orange-500/30 bg-orange-500/10 px-1.5 py-0 text-[11px] text-orange-600 dark:text-orange-400">
                            <History className="mr-1 size-3" />
                            {t('retriedBadge', { count: log.failed_attempt_count })}
                        </Badge>
                    )}
                </span>
                <span className="ml-auto hidden lg:inline font-mono text-[11px] text-muted-foreground/70">
                    {log.request_id}
                </span>
            </MorphingDialogTitle>

            <MorphingDialogDescription className="flex-1 min-h-0">
                <div className="grid grid-cols-1 grid-rows-2 md:grid-cols-2 md:grid-rows-1 gap-4 h-full min-h-0">
                    {/* 左侧面板：实时分组控制 / 请求正文 */}
                    <div className="flex flex-col rounded-2xl border border-border bg-muted/30 overflow-hidden min-h-0">
                        <div className="flex min-h-10 shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-b border-border bg-muted/50 py-1 pl-1 pr-3 md:pr-4">
                            <Tabs value={leftTab} onValueChange={(value) => setLeftTab(value as 'request' | 'group')}>
                                <TabsList variant="text" className="p-0">
                                    <TabsTrigger value="group" className="pr-0">
                                        {t('group')}
                                    </TabsTrigger>
                                    <span aria-hidden="true" className="mx-1 inline-flex h-full -translate-y-px items-center text-sm font-medium leading-none text-muted-foreground/50">/</span>
                                    <TabsTrigger value="request" className="pl-0">
                                        {t('requestContent')}
                                    </TabsTrigger>
                                </TabsList>
                            </Tabs>
                            {leftTab === 'request' && (
                                <div className="ml-auto flex shrink-0 flex-wrap items-center gap-1.5">
                                    {parsedRequestBody?.isJson && (
                                        <button
                                            type="button"
                                            title={requestExpanded ? t('collapseDeep') : t('expandAll')}
                                            aria-label={requestExpanded ? t('collapseDeep') : t('expandAll')}
                                            onClick={() => {
                                                setRequestExpanded((current) => !current);
                                                setRequestViewKey((current) => current + 1);
                                            }}
                                            className="rounded-md p-1.5 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                                        >
                                            {requestExpanded
                                                ? <ChevronsDownUp className="size-3.5" />
                                                : <ChevronsUpDown className="size-3.5" />}
                                        </button>
                                    )}
                                    {requestBody.data?.status !== 'evicted' && requestBody.data?.content && (
                                        <CopyIconButton
                                            text={requestBody.data.content}
                                            className="rounded-md p-1.5 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                                            copyIconClassName="size-3.5"
                                            checkIconClassName="size-3.5"
                                        />
                                    )}
                                    {log.request_body_status === 'truncated' && (
                                        <Badge variant="outline" className="text-[10px] border-orange-500/30 text-orange-600 dark:text-orange-400">
                                            {t('payloadTruncated')}
                                        </Badge>
                                    )}
                                    {log.request_body_status === 'evicted' && (
                                        <Badge variant="outline" className="text-[10px] text-muted-foreground">
                                            {t('payloadEvicted')}
                                        </Badge>
                                    )}
                                    <Badge variant="secondary" className="text-xs">
                                        {normalPromptTokens.toLocaleString()} {t('tokens')}
                                    </Badge>
                                </div>
                            )}
                        </div>
                        <div className="flex-1 overflow-auto min-h-0">
                            {!detailReady ? (
                                <div className="flex h-full items-center justify-center">
                                    <Loader2 className="size-5 animate-spin text-muted-foreground" />
                                </div>
                            ) : leftTab === 'request' ? (
                                requestBody.isLoading ? (
                                    <div className="flex h-full items-center justify-center">
                                        <Loader2 className="size-5 animate-spin text-muted-foreground" />
                                    </div>
                                ) : requestBody.error ? (
                                    <div className="flex h-full flex-col items-center justify-center gap-2 px-4 text-xs text-destructive-text">
                                        <AlertCircle className="size-5" />
                                        <span>{t('detailUnavailable')}</span>
                                    </div>
                                ) : requestBody.data?.status === 'evicted' ? (
                                    <div className="flex h-full flex-col items-center justify-center gap-2 px-4 text-xs text-muted-foreground">
                                        <AlertCircle className="size-5" />
                                        <span>{t('payloadEvictedHint')}</span>
                                    </div>
                                ) : (
                                    <JsonContent
                                        parsed={parsedRequestBody}
                                        fallbackText={t('noRequestContent')}
                                        expanded={requestExpanded}
                                        viewKey={requestViewKey}
                                    />
                                )
                            ) : log.group_id > 0 && groupQuery.isLoading && !activeGroup ? (
                                <div className="flex h-full items-center justify-center">
                                    <Loader2 className="size-5 animate-spin text-muted-foreground" />
                                </div>
                            ) : log.group_id > 0 && groupQuery.error && !activeGroup ? (
                                <div className="flex h-full flex-col items-center justify-center gap-2 px-4 text-xs text-destructive-text">
                                    <AlertCircle className="size-5" />
                                    <span>{tCommon('loadFailed')}</span>
                                    <button
                                        type="button"
                                        onClick={() => void groupQuery.refetch()}
                                        className="rounded-lg border border-border px-2.5 py-1 text-foreground transition-colors hover:bg-muted"
                                    >
                                        {tCommon('retry')}
                                    </button>
                                </div>
                            ) : !activeGroup ? (
                                <div className="flex h-full items-center justify-center px-4 text-xs text-muted-foreground">
                                    {t('groupUnavailable')}
                                </div>
                            ) : !activeGroup.items.length ? (
                                <div className="flex h-full items-center justify-center px-4 text-xs text-muted-foreground">
                                    {t('noGroupItems')}
                                </div>
                            ) : (
                                <div className="divide-y divide-border">
                                    {aggregateMembers(activeGroup.items.map((item) => ({
                                        id: String(item.channel_grant_id), channel_grant_id: item.channel_grant_id,
                                        channel_model_id: item.channel_model_id, channel_key_id: item.channel_key_id,
                                        automatic: item.automatic, name: item.model_name, enabled: item.available,
                                        channel_id: item.channel_id, channel_name: item.channel_name,
                                        key_name: item.key_name, protocols: item.protocols, item_id: item.id,
                                    }))).map((node) => {
                                        const { Icon: ItemIcon, className: itemIconClassName } = getModelIcon(node.model_name);
                                        const stats = getNodeRuntimeStats(node, activeGroup, now);
                                        const single = node.members.length === 1;
                                        const member = node.members[0];
                                        const target = node.members.find((current) => getMemberRuntimeState(current, activeGroup, now).status === 'ok') ?? member;
                                        const itemCurrent = switchingItemId !== null
                                            ? node.members.some((current) => current.item_id === switchingItemId)
                                            : stats.isActive;
                                        return (
                                            <button
                                                key={node.key}
                                                type="button"
                                                aria-pressed={itemCurrent}
                                                disabled={activeGroup.mode === 'failover' || switchingItemId !== null || stopRequest.isPending}
                                                onClick={async () => {
                                                    if (activeGroup.mode === 'failover' || target.item_id === undefined) return;
                                                    const isCurrent = stats.isActive;
                                                    setSwitchingItemId(isCurrent ? 0 : target.item_id);
                                                    try {
                                                        await updateActiveItem.mutateAsync({ id: activeGroup.id, active_item_id: isCurrent ? 0 : target.item_id });
                                                        if (log.sending) {
                                                            await stopRequest.mutateAsync({ requestId: log.request_id, round: log.round });
                                                        }
                                                        toast.success(isCurrent ? t('channelCleared') : t('channelChanged'));
                                                    } catch (cause) {
                                                        toast.error(t('channelChangeFailed'), { description: cause instanceof Error ? cause.message : undefined });
                                                    } finally {
                                                        setSwitchingItemId(null);
                                                    }
                                                }}
                                                className="flex w-full items-center gap-2.5 rounded-lg px-3 py-2.5 text-left text-xs transition-colors hover:bg-muted/50 disabled:cursor-default disabled:hover:bg-transparent"
                                            >
                                                <ItemIcon aria-hidden="true" className={itemIconClassName} width={20} height={20} />
                                                <span className="min-w-0 flex-1">
                                                    <span className="block truncate font-semibold text-foreground">{node.model_name}</span>
                                                    <span className="block truncate text-[11px] text-muted-foreground">
                                                        {single && member.key_name ? node.channel_name + ' · ' + member.key_name : node.channel_name}
                                                    </span>
                                                </span>
                                                {!single && <PoolHealthBadge {...stats} />}
                                                <MemberStatus group={activeGroup} channelModelId={node.channel_model_id}
                                                    itemId={single ? member.item_id : undefined} channelKeyId={single ? member.channel_key_id : undefined}
                                                    now={now} active={itemCurrent} />
                                            </button>
                                        );
                                    })}
                                </div>
                            )}
                        </div>
                    </div>

                    {/* 右侧面板：响应内容 / 调度轨迹 双 Tab（成功后仍可随时回溯所有失败与熔断轮次） */}
                    <div className="flex flex-col rounded-2xl border border-border bg-muted/30 overflow-hidden min-h-0">
                        <div className="flex min-h-10 shrink-0 flex-wrap items-center gap-x-2 gap-y-1 border-b border-border bg-muted/50 py-1 pl-1 pr-3 md:pr-4">
                            <Tabs value={rightTab} onValueChange={(value) => setRightTab(value as 'response' | 'attempts')}>
                                <TabsList variant="text" className="p-0">
                                    <TabsTrigger value="response" className="pr-0">
                                        {requestFailed && !log.has_response_body ? t('errorInfo') : t('responseContent')}
                                    </TabsTrigger>
                                    <span aria-hidden="true" className="mx-1 inline-flex h-full -translate-y-px items-center text-sm font-medium leading-none text-muted-foreground/50">/</span>
                                    <TabsTrigger value="attempts" className="pl-0 gap-1.5">
                                        <span>{t('retryDetails')}</span>
                                        {log.attempt_count > 0 && (
                                            <Badge
                                                variant="secondary"
                                                className={cn(
                                                    'px-1.5 py-0 text-[10px] tabular-nums',
                                                    log.failed_attempt_count > 0 && 'bg-orange-500/15 text-orange-600 dark:text-orange-400',
                                                )}
                                            >
                                                {log.attempt_count}
                                            </Badge>
                                        )}
                                    </TabsTrigger>
                                </TabsList>
                            </Tabs>
                            <div className="ml-auto flex shrink-0 flex-wrap items-center gap-1.5">
                                {log.status === 'running' && log.sending && activeGroup?.mode === 'manual' && (
                                    <button
                                        type="button"
                                        disabled={stopRequest.isPending}
                                        onClick={async () => {
                                            try {
                                                await stopRequest.mutateAsync({ requestId: log.request_id, round: log.round });
                                            } catch (cause) {
                                                toast.error(t('stopFailed'), { description: cause instanceof Error ? cause.message : undefined });
                                            }
                                        }}
                                        className="flex items-center gap-1.5 whitespace-nowrap rounded-md px-2 py-1 text-xs text-destructive-text transition-colors hover:bg-destructive/10 disabled:opacity-50"
                                    >
                                        {stopRequest.isPending ? <Loader2 className="size-3.5 animate-spin" /> : <Square className="size-3.5" />}
                                        {t('stopRound')}
                                    </button>
                                )}
                                {requestActive && (
                                    <button
                                        type="button"
                                        disabled={stopRequest.isPending}
                                        onClick={async () => {
                                            try {
                                                await stopRequest.mutateAsync({ requestId: log.request_id });
                                            } catch (cause) {
                                                toast.error(t('cancelFailed'), { description: cause instanceof Error ? cause.message : undefined });
                                            }
                                        }}
                                        className="flex items-center gap-1.5 whitespace-nowrap rounded-md px-2 py-1 text-xs text-destructive-text transition-colors hover:bg-destructive/10 disabled:opacity-50"
                                    >
                                        {stopRequest.isPending ? <Loader2 className="size-3.5 animate-spin" /> : <Square className="size-3.5" />}
                                        {t('cancelRequest')}
                                    </button>
                                )}
                                {rightTab === 'response' && responseCommitted && (
                                    <Badge variant="secondary" className="text-xs">
                                        {statusT('committed')}
                                    </Badge>
                                )}
                                {rightTab === 'response' && !requestActive && (log.status === 'success' || log.has_response_body) && (
                                    <>
                                        {parsedResponseBody?.isJson && (
                                            <button
                                                type="button"
                                                title={responseExpanded ? t('collapseDeep') : t('expandAll')}
                                                aria-label={responseExpanded ? t('collapseDeep') : t('expandAll')}
                                                onClick={() => {
                                                    setResponseExpanded((current) => !current);
                                                    setResponseViewKey((current) => current + 1);
                                                }}
                                                className="rounded-md p-1.5 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                                            >
                                                {responseExpanded
                                                    ? <ChevronsDownUp className="size-3.5" />
                                                    : <ChevronsUpDown className="size-3.5" />}
                                            </button>
                                        )}
                                        {responseBody.data?.status !== 'evicted' && responseBody.data?.content && (
                                            <CopyIconButton
                                                text={responseBody.data.content}
                                                className="rounded-md p-1.5 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
                                                copyIconClassName="size-3.5"
                                                checkIconClassName="size-3.5"
                                            />
                                        )}
                                        {log.response_body_status === 'partial' && (
                                            <Badge variant="outline" className="text-[10px] border-orange-500/30 text-orange-600 dark:text-orange-400">
                                                {t('payloadPartial')}
                                            </Badge>
                                        )}
                                        {log.response_body_status === 'truncated' && (
                                            <Badge variant="outline" className="text-[10px] border-orange-500/30 text-orange-600 dark:text-orange-400">
                                                {t('payloadTruncated')}
                                            </Badge>
                                        )}
                                        <Badge variant="secondary" className="text-xs">
                                            {log.usage.completion_tokens.toLocaleString()} {t('tokens')}
                                        </Badge>
                                    </>
                                )}
                            </div>
                        </div>
                        <div className="min-h-0 flex-1 overflow-auto">
                            {!detailReady ? (
                                <div className="flex h-full items-center justify-center">
                                    <Loader2 className="size-5 animate-spin text-muted-foreground" />
                                </div>
                            ) : rightTab === 'attempts' ? (
                                attemptsQuery.isLoading ? (
                                    <div className="flex h-full items-center justify-center">
                                        <Loader2 className="size-5 animate-spin text-muted-foreground" />
                                    </div>
                                ) : attemptsQuery.error ? (
                                    <div className="flex h-full flex-col items-center justify-center gap-2 px-4 text-xs text-destructive-text">
                                        <AlertCircle className="size-5" />
                                        <span>{t('attemptsLoadFailed')}</span>
                                    </div>
                                ) : attempts.length === 0 ? (
                                    <div className="flex h-full items-center justify-center gap-2 text-xs text-muted-foreground">
                                        {log.status === 'running' && <Loader2 className="size-4 animate-spin" />}
                                        {isWaitingForSelection ? t('waitingChannelSelection') : formatWaitReason(log.wait_reason, t)}
                                    </div>
                                ) : (
                                    <div className="divide-y divide-border">
                                        {log.status === 'running' && !log.sending && log.wait_reason && (
                                            <div className="flex items-center gap-2 bg-orange-500/5 px-3 py-2 text-xs text-orange-600 dark:text-orange-400">
                                                <Loader2 className="size-3.5 animate-spin shrink-0" />
                                                <span>{formatWaitReason(log.wait_reason, t)}</span>
                                            </div>
                                        )}
                                        {omittedCount > 0 && (
                                            <div className="px-3 py-2 text-[11px] text-muted-foreground bg-muted/40">
                                                {t('omittedAttempts', { count: omittedCount })}
                                            </div>
                                        )}
                                        {attempts.map((attempt) => {
                                            const actionBadge = formatRouteAction(attempt, t);
                                            const attemptModeBadge = formatGroupModeBadge(attempt.group_mode, t);
                                            const attemptSourceBadge = formatRouteSourceBadge(attempt.route_source, attempt.is_probe, true, t);
                                            const diagnostics = formatAttemptDiagnostics(attempt, t, healthT);
                                            const errContent = attempt.error_detail || attempt.error_summary || '';
                                            return (
                                                <div key={attempt.attempt_no} className="flex flex-col gap-1.5 px-3 py-2.5 text-xs">
                                                    <div className="flex flex-wrap items-center gap-1.5">
                                                        <span className="shrink-0 tabular-nums text-muted-foreground">
                                                            {formatRoundStartedAt(attempt.started_at)}
                                                        </span>
                                                        <span className="shrink-0 text-muted-foreground font-medium">
                                                            {t('attemptIndex', { index: attempt.attempt_no })}
                                                        </span>
                                                        {attemptModeBadge && (
                                                            <Badge variant="outline" className={cn('px-1 py-0 text-[10px]', attemptModeBadge.className)}>
                                                                {attemptModeBadge.label}
                                                            </Badge>
                                                        )}
                                                        <span className="shrink-0 font-semibold text-foreground">
                                                            {attempt.channel_name} · {attempt.key_name}
                                                        </span>
                                                        <span className="text-[11px] text-muted-foreground truncate">
                                                            {attempt.target_model}
                                                        </span>
                                                        {attemptSourceBadge && (
                                                            <Badge variant="outline" className={cn('px-1 py-0 text-[10px]', attemptSourceBadge.className)}>
                                                                {attemptSourceBadge.label}
                                                            </Badge>
                                                        )}
                                                        {attempt.http_status ? (
                                                            <Badge variant="outline" className="px-1 py-0 text-[10px] tabular-nums">
                                                                HTTP {attempt.http_status}
                                                            </Badge>
                                                        ) : null}
                                                        {actionBadge && (
                                                            <Badge
                                                                variant="outline"
                                                                className={cn(
                                                                    'px-1.5 py-0 text-[10px]',
                                                                    actionBadge.tone === 'red' && 'border-destructive/30 bg-destructive/10 text-destructive-text',
                                                                    actionBadge.tone === 'orange' && 'border-orange-500/30 bg-orange-500/10 text-orange-600 dark:text-orange-400',
                                                                    actionBadge.tone === 'green' && 'border-emerald-500/30 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400',
                                                                    actionBadge.tone === 'muted' && 'border-border text-muted-foreground',
                                                                )}
                                                            >
                                                                {actionBadge.tone === 'green' && <CheckCircle2 className="mr-0.5 size-3" />}
                                                                {actionBadge.tone === 'red' && <ShieldAlert className="mr-0.5 size-3" />}
                                                                {actionBadge.label}
                                                            </Badge>
                                                        )}
                                                        {attempt.duration_ms > 0 && (
                                                            <span className="tabular-nums text-[11px] text-muted-foreground">
                                                                {formatMilliseconds(attempt.duration_ms)}
                                                            </span>
                                                        )}
                                                        {attempt.status === 'running' || attempt.status === 'committed' ? (
                                                            <Loader2 className="ml-auto size-3.5 animate-spin text-muted-foreground" />
                                                        ) : errContent ? (
                                                            <CopyIconButton
                                                                text={errContent}
                                                                className="ml-auto p-1 rounded-md text-destructive-text/80 hover:text-destructive-text hover:bg-destructive/10 transition-colors"
                                                                copyIconClassName="size-3.5"
                                                                checkIconClassName="size-3.5"
                                                            />
                                                        ) : null}
                                                    </div>
                                                    {diagnostics.parts.length > 0 && (
                                                        <div
                                                            className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11px] text-muted-foreground tabular-nums"
                                                            title={diagnostics.rawTitle || undefined}
                                                        >
                                                            {diagnostics.parts.map((part, index) => (
                                                                <span key={`${index}-${part}`} className="inline-flex items-center gap-1.5">
                                                                    {index > 0 && <span aria-hidden="true">·</span>}
                                                                    <span>{part}</span>
                                                                </span>
                                                            ))}
                                                        </div>
                                                    )}
                                                    {errContent && (
                                                        <div className="text-[11px] leading-relaxed text-destructive-text whitespace-pre-wrap wrap-break-word rounded-lg bg-destructive/5 border border-destructive/15 px-2.5 py-1.5">
                                                            {errContent}
                                                        </div>
                                                    )}
                                                </div>
                                            );
                                        })}
                                    </div>
                                )
                            ) : isWaitingForSelection ? (
                                <div className="flex h-full items-center justify-center gap-2 text-xs text-muted-foreground">
                                    <Loader2 className="size-4 animate-spin" />
                                    {t('waitingChannelSelection')}
                                </div>
                            ) : log.status === 'running' ? (
                                <div className="flex h-full items-center justify-center gap-2 text-xs text-muted-foreground">
                                    <Loader2 className="size-4 animate-spin" />
                                    {formatWaitReason(log.wait_reason, t)}
                                </div>
                            ) : responseCommitted ? (
                                <div className="flex h-full items-center justify-center gap-2 text-xs text-muted-foreground">
                                    <Loader2 className="size-4 animate-spin" />
                                    {t('responseStreaming')}
                                </div>
                            ) : requestFailed && !log.has_response_body ? (
                                <div className="p-4 space-y-2">
                                    {log.cancel_reason && (
                                        <Badge variant="outline" className="text-xs">
                                            {formatCancelReason(log.cancel_reason, t)}
                                        </Badge>
                                    )}
                                    <JsonContent content={errorText} fallbackText={t('noResponseContent')} />
                                </div>
                            ) : responseBody.isLoading ? (
                                <div className="flex h-full items-center justify-center">
                                    <Loader2 className="size-5 animate-spin text-muted-foreground" />
                                </div>
                            ) : responseBody.error ? (
                                <div className="flex h-full flex-col items-center justify-center gap-2 px-4 text-xs text-destructive-text">
                                    <AlertCircle className="size-5" />
                                    <span>{t('detailUnavailable')}</span>
                                </div>
                            ) : responseBody.data?.status === 'evicted' ? (
                                <div className="flex h-full flex-col items-center justify-center gap-2 px-4 text-xs text-muted-foreground">
                                    <AlertCircle className="size-5" />
                                    <span>{t('payloadEvictedHint')}</span>
                                </div>
                            ) : (
                                <>
                                    {requestFailed && errorText && (
                                        <div className="m-3 mb-0 rounded-xl border border-destructive/20 bg-destructive/10 px-3 py-2 text-xs text-destructive-text">
                                            {log.cancel_reason ? `${formatCancelReason(log.cancel_reason, t)}: ` : ''}{errorText}
                                        </div>
                                    )}
                                    <JsonContent
                                        parsed={parsedResponseBody}
                                        fallbackText={t('noResponseContent')}
                                        expanded={responseExpanded}
                                        viewKey={responseViewKey}
                                    />
                                </>
                            )}
                        </div>
                    </div>
                </div>
            </MorphingDialogDescription>

            <div className="flex w-full shrink-0 flex-wrap items-center gap-3 pt-4 mt-auto text-xs text-muted-foreground md:gap-4">
                <LogMetrics log={log} now={now} />
            </div>
        </MorphingDialogContent>
    );
}

// LogCardBody 渲染日志概览卡片，状态全部直接来自服务端快照，不受滚动卸载或页面刷新影响。
function LogCardBody({ log }: { log: RelayLogOverview }) {
    const t = useTranslations('log.card');
    const { isOpen } = useMorphingDialog();
    const [now, setNow] = useState(() => Date.now());
    const actualModel = log.target_model || log.model;
    const { Icon, className: iconClassName } = getModelIcon(actualModel);
    const groupModeBadge = formatGroupModeBadge(log.group_mode, t);
    const routeSourceBadge = formatRouteSourceBadge(log.route_source, false, false, t);
    const requestRunning = log.status === 'running' || log.status === 'committed';

    // 仅在请求进行中或弹窗打开时按 500ms 刷新, 避免已完成日志持续触发重渲染。
    useEffect(() => {
        if (!requestRunning && !isOpen) return;
        const timer = window.setInterval(() => setNow(Date.now()), 500);
        return () => window.clearInterval(timer);
    }, [isOpen, requestRunning]);

    // 卡片底部提示：
    // 1. 运行中：展示精确对应轮次的最近错误或当前等待原因；
    // 2. 失败/取消：展示终态错误（若因取消结束但此前有尝试报错，一并提示）；
    // 3. 成功但经历过失败重试：展示简洁可点击的橙色重试溯源提示，不再在成功后彻底抹除痕迹。
    const banner = useMemo(() => {
        if (log.status === 'running') {
            if (log.last_attempt_error) {
                return {
                    tone: 'red' as const,
                    text: `${t('attemptIndex', { index: log.last_attempt_round || log.round })}: ${log.last_attempt_error}`,
                };
            }
            if (!log.sending && log.wait_reason) {
                return {
                    tone: 'orange' as const,
                    text: formatWaitReason(log.wait_reason, t),
                };
            }
            return null;
        }
        if (log.status === 'failed' || log.status === 'canceled') {
            const prefix = log.cancel_reason ? `${formatCancelReason(log.cancel_reason, t)}: ` : '';
            const detail = log.error || log.last_attempt_error || '';
            if (!prefix && !detail) return null;
            return {
                tone: 'red' as const,
                text: `${prefix}${detail}`,
            };
        }
        if (log.status === 'success' && log.failed_attempt_count > 0 && log.last_attempt_error) {
            return {
                tone: 'orange' as const,
                text: `${t('retriedSummary', { count: log.failed_attempt_count, round: log.last_attempt_round || 1 })}: ${log.last_attempt_error}`,
            };
        }
        return null;
    }, [log, t]);

    return (
        <>
            <MorphingDialogTrigger
                className="rounded-3xl border border-border bg-card w-full text-left"
            >
                <div className="p-4 grid grid-cols-[auto_1fr] gap-4 items-start">
                    <Icon aria-hidden="true" className={cn('hidden md:block', iconClassName)} width={40} height={40} />
                    <div className="min-w-0 flex flex-col gap-3 col-span-2 md:col-span-1">
                        <div className="flex flex-wrap items-center gap-x-2 gap-y-1 min-w-0 text-sm">
                            <span className="flex w-full min-w-0 items-center gap-2 md:w-auto">
                                <span className="shrink-0 text-xs text-muted-foreground/70"><span className="md:hidden">{PROTOCOL_LABELS[log.protocol]?.charAt(0) ?? '-'}</span><span className="hidden md:inline">{PROTOCOL_LABELS[log.protocol] ?? '-'}</span></span>
                                <span className="font-semibold text-card-foreground truncate">
                                    {log.model || t('unknownModel')}
                                </span>
                                {groupModeBadge && (
                                    <Badge variant="outline" className={cn('shrink-0 px-1.5 py-0 text-[11px] font-medium', groupModeBadge.className)}>
                                        {groupModeBadge.label}
                                    </Badge>
                                )}
                                {log.reasoning_effort && (
                                    <Badge variant="secondary" className="max-w-32 bg-violet-500/10 px-1.5 py-0 text-xs text-violet-700 dark:text-violet-300">
                                        <Brain aria-hidden="true" />
                                        <span className="truncate">{log.reasoning_effort}</span>
                                    </Badge>
                                )}
                                {requestRunning
                                    ? <Loader2 className={cn('size-3.5 shrink-0 animate-spin', log.status === 'committed' ? 'text-green-500' : log.failed_attempt_count > 0 ? 'text-red-500' : 'text-muted-foreground/50')} />
                                    : <ArrowRight className="size-3.5 shrink-0 text-muted-foreground/50" />}
                            </span>
                            <span className="flex w-full min-w-0 items-center gap-2 md:w-auto">
                                <span className="shrink-0 text-xs text-muted-foreground/70"><span className="md:hidden">{PROTOCOL_LABELS[log.target_protocol]?.charAt(0) ?? '-'}</span><span className="hidden md:inline">{PROTOCOL_LABELS[log.target_protocol] ?? '-'}</span></span>
                                <Badge
                                    variant="secondary"
                                    className="shrink-0 border border-border/60 text-xs px-1.5 py-0"
                                >
                                    {log.target_channel_key || '-'}
                                </Badge>
                                <span className="text-muted-foreground truncate">
                                    {actualModel}
                                </span>
                                {routeSourceBadge && (
                                    <Badge variant="outline" className={cn('shrink-0 px-1.5 py-0 text-[10px] font-medium', routeSourceBadge.className)}>
                                        {routeSourceBadge.label}
                                    </Badge>
                                )}
                                {log.status === 'success' && log.failed_attempt_count > 0 && (
                                    <Badge variant="outline" className="shrink-0 border-orange-500/30 bg-orange-500/10 px-1.5 py-0 text-[10px] text-orange-600 dark:text-orange-400">
                                        <AlertTriangle className="mr-0.5 size-2.5" />
                                        {t('retriedBadge', { count: log.failed_attempt_count })}
                                    </Badge>
                                )}
                            </span>
                        </div>
                        <div className="grid grid-cols-2 gap-x-3 gap-y-1.5 text-xs tabular-nums text-muted-foreground sm:grid-cols-4 lg:grid-cols-6 xl:grid-cols-11">
                            <LogMetrics log={log} now={now} />
                        </div>
                        {banner && (
                            <div
                                className={cn(
                                    'p-2.5 rounded-xl border overflow-hidden',
                                    banner.tone === 'red'
                                        ? 'bg-destructive/10 border-destructive/20'
                                        : 'bg-orange-500/10 border-orange-500/20',
                                )}
                            >
                                <p
                                    className={cn(
                                        'text-xs line-clamp-1 whitespace-pre-line',
                                        banner.tone === 'red' ? 'text-destructive-text' : 'text-orange-700 dark:text-orange-300',
                                    )}
                                >
                                    {banner.text}
                                </p>
                            </div>
                        )}
                    </div>
                </div>
            </MorphingDialogTrigger>

            <MorphingDialogContainer>
                <LogDetail log={log} now={now} />
            </MorphingDialogContainer>
        </>
    );
}

// LogCard 展示一条日志概览, 并在弹窗打开时加载详情。
export const LogCard = memo(function LogCard({ log }: { log: RelayLogOverview }) {
    return (
        <MorphingDialog>
            <LogCardBody log={log} />
        </MorphingDialog>
    );
});
