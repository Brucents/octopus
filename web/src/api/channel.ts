import { queryOptions, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { apiRequest } from './client';
import { channelStatsQueryOptions, modelListQueryOptions } from './queries';
import { formatStatsMetrics, type StatsMetrics, type StatsMetricsFormatted } from './stats';

// Protocol 是渠道支持的上游线协议位掩码，位值与后端 model.Protocol 一致，不可变更。
// 一个模型可同时支持多个协议，按位或组合；1 << 0 由后端保留待用。
export const Protocol = {
    OpenAIChatCompletion: 1 << 1,
    OpenAIResponse: 1 << 2,
    AnthropicMessage: 1 << 3,
} as const;

// Dialect 是上游在标准协议之上的方言，决定出站转换器的厂商特化配置。
// 地址与路径不属于方言范畴，由前端按服务商预填到渠道字段上。
export type Dialect = 'generic';

type CustomHeader = {
    header_key: string;
    header_value: string;
};

// 渠道凭据按 ID 更新，改名时保留分组规则与授权关联。
export type ChannelKey = {
    id: number; // 新增时传 0。
    name: string;
    key: string;
    enabled: boolean;
};

export type KeyHealthStatus = 'ok' | 'cooling' | 'invalid';

export type KeyHealthState = {
    channel_key_id: number;
    channel_id: number;
    status: KeyHealthStatus;
    cooldown_until: number;
    reason?: string;
    updated_at: number;
    revision?: number;
};

export type ChannelHealthSummary = {
    total: number;
    available: number;
    cooling: number;
    invalid: number;
    disabled: number;
};

export type ChannelKeyRuntime = {
    id: number;
    channel_id: number;
    name: string;
    masked_key: string;
    enabled: boolean;
    status: KeyHealthStatus;
    cooldown_until: number;
    reason?: string;
    updated_at: number;
    revision?: number;
};

// ChannelModel 是渠道提供的一个上游模型及其支持的协议集合。
// 协议端点是渠道商的属性，同一模型下不同凭据共享同一份协议位。
export type ChannelModel = {
    name: string;
    protocols: number; // Protocol 位掩码。
};

// ChannelGrant 是渠道内的一条上游授权：指定模型可使用指定凭据，也是转发的最小单位。
// 两侧按名称引用，读写同构：名称在渠道内唯一，新增的模型与凭据在后端同一事务内才分配主键，
// 故提交侧只能按名称引用，读侧也随之给名称，页面无需在主键与名称之间翻译。
// 授权本身没有启用状态: 不再授权即删掉该组合, 临时收回则停用凭据。
export type ChannelGrant = {
    model_name: string;
    key_name: string;
};

// ChannelGrantCandidate 是分组页可选取的一条授权，字段与 GroupItem 的展示字段一一对应。
// 分组页由此不必拉整份渠道列表：那里带着统计、路径、代理与凭据明文，与选取成员无关。
// available 与分组成员同一口径，均由后端定稿，前后端不会各判一套。
export type ChannelGrantCandidate = {
    id: number; // 授权主键，分组成员按它引用。
    channel_model_id: number;
    channel_key_id: number;
    channel_id: number;
    channel_name: string;
    model_name: string;
    key_name: string;
    protocols: number; // Protocol 位掩码。
    available: boolean;
};

/**
 * 渠道完整配置（与后端 model.ChannelDetail 对齐）
 * 读写同构：编辑表单读到什么形状就提交什么形状，故创建与更新共用此类型，无需另建提交类型。
 * 提交即全量，未列出的凭据与模型会被删除并级联删除其授权；创建时 id 取 0，由后端分配。
 * keys、models、grants 和 custom_header 恒为数组，后端读取侧承诺不为 null。
 */
export type ChannelDetail = {
    id: number;
    revision: number; // 配置版本号，更新时用于乐观锁校验。
    name: string;
    dialect: Dialect;
    protocols: number; // 渠道声明的上游协议位掩码；0 表示按探测结果自动决定，非 0 时渠道内所有模型统一以它为准。
    enabled: boolean;
    base_url: string; // 上游地址，各协议共用。
    openai_chat_completion_path: string;
    openai_response_path: string;
    anthropic_message_path: string;
    keys: ChannelKey[];
    models: ChannelModel[]; // 上游模型名称及其支持的协议。
    grants: ChannelGrant[];
    proxy: boolean;
    custom_header: CustomHeader[];
    param_override: string;
    channel_proxy: string;
    match_regex: string;
};

// ChannelModelStats 是单个渠道模型的累计统计，自带名称。
export type ChannelModelStats = StatsMetrics & {
    model_id: number;
    model_name: string;
};

// ChannelStats 是单个渠道及其模型的累计统计，自带名称与启停状态。
// 这一份同时充当渠道列表项：列表页要展示的名称、启停与模型个数（即 models.length）都在此，
// 故没有单独的渠道概览接口，整份配置在点开编辑时由 useChannelDetail 单独取。
export type ChannelStats = StatsMetrics & {
    channel_id: number;
    channel_name: string;
    enabled: boolean;
    models: ChannelModelStats[];
    key_health_summary: ChannelHealthSummary;
};

// ChannelModelStatsFormatted 是单个渠道模型的展示用统计。
export type ChannelModelStatsFormatted = {
    model_id: number;
    model_name: string;
    formatted: StatsMetricsFormatted;
};

// ChannelStatsFormatted 是单个渠道及其模型的展示用统计，同时充当渠道列表项。
// 名称与启停随统计一并给出，列表页由此只消费这一条查询：模型个数即 models.length，
// 整份配置在点开编辑时由 useChannelDetail 单独取。
export type ChannelStatsFormatted = {
    channel_id: number;
    channel_name: string;
    enabled: boolean;
    models: ChannelModelStatsFormatted[];
    formatted: StatsMetricsFormatted;
    key_health_summary: ChannelHealthSummary;
};

// FetchModelRequest 按指定凭据试拉上游模型列表。
// 渠道尚未保存时也可试拉，故随请求携带整份渠道配置：探测用的地址、协议路径、代理、Header 与过滤表达式
// 必须和保存后生效的完全一致，直接给编辑态即可，探测用不上的字段后端忽略。
// 名称可为空：探测常发生在渠道尚未命名时，后端只要求地址非空。
// 不带协议：后端按渠道声明的上游协议探测对应侧；未声明时同时探 OpenAI 与 Anthropic 两侧。
export type FetchModelRequest = {
    channel: Omit<ChannelDetail, 'id' | 'revision' | 'keys' | 'models' | 'grants'>;
    key: string;
};

// FetchModel 是探测到的单个上游模型及其支持的协议集合。
// 渠道未声明上游协议时：OpenAI 侧记为 Responses 而非 Chat（Chat Completions 已被官方标记弃用），
// Anthropic 侧记为 Messages；渠道声明了上游协议时统一返回声明值。
export type FetchModel = {
    name: string;
    protocols: number; // Protocol 位掩码。
};

// channelGrantListQueryOptions 供分组页查询可选授权。
// 与渠道列表分开: 选取成员只需名称与可用性, 拉整份渠道会连带路径, 代理与凭据明文。
export const channelGrantListQueryOptions = queryOptions({
    queryKey: ['channels', 'grants'],
    queryFn: ({ signal }) => apiRequest<ChannelGrantCandidate[]>('/api/v1/channel/grants', { signal }),
});

// useChannelGrantList 获取分组页可选的全部渠道授权。
export function useChannelGrantList(enabled = true) {
    return useQuery({ ...channelGrantListQueryOptions, enabled, refetchOnMount: 'always' });
}

// channelStatsFormattedQueryOptions 统一渠道统计查询, 格式化和刷新策略。
// 与配置分开刷新: 统计每次转发都在变, 配置只在人工改动后由 mutation 失效。
const channelStatsFormattedQueryOptions = queryOptions({
    ...channelStatsQueryOptions,
    select: (data) => data.map((item): ChannelStatsFormatted => ({
        channel_id: item.channel_id,
        channel_name: item.channel_name,
        enabled: item.enabled,
        key_health_summary: item.key_health_summary ?? { total: 0, available: 0, cooling: 0, invalid: 0, disabled: 0 },
        models: item.models.map((channelModel) => ({
            model_id: channelModel.model_id,
            model_name: channelModel.model_name,
            formatted: formatStatsMetrics(channelModel),
        })),
        formatted: formatStatsMetrics(item),
    })),
    refetchInterval: 30000,
    refetchOnMount: 'always',
});

// useChannelStats 获取全部渠道及其模型的展示用统计, 也是渠道列表页的数据来源。
export function useChannelStats(enabled = true) {
    return useQuery({ ...channelStatsFormattedQueryOptions, enabled });
}

export const channelHealthQueryKey = (id: number) => ['channels', 'health', id] as const;

export function useChannelHealth(id: number | undefined, enabled = true) {
    return useQuery({
        queryKey: channelHealthQueryKey(id ?? 0),
        queryFn: ({ signal }) => apiRequest<ChannelKeyRuntime[]>(`/api/v1/channel/${id}/health`, { signal }),
        enabled: enabled && id !== undefined,
        refetchOnMount: 'always',
    });
}

// 仅更新已有的运行态条目；SSE 与人工恢复共用，按单调版本号优先防止较旧事件覆盖新状态。
export function applyKeyHealthUpdate(keys: ChannelKeyRuntime[] | undefined, state: KeyHealthState) {
    return keys?.map((key) => {
        if (key.id !== state.channel_key_id) return key;
        const incomingRev = state.revision ?? 0;
        const currentRev = key.revision ?? 0;
        const newer = incomingRev > 0 && currentRev > 0
            ? incomingRev >= currentRev
            : state.updated_at >= key.updated_at;
        if (!newer) return key;
        return {
            ...key,
            status: state.status,
            cooldown_until: state.cooldown_until,
            reason: state.reason,
            updated_at: state.updated_at,
            revision: incomingRev || key.revision,
        };
    });
}

export function useResetKeyHealth() {
    const queryClient = useQueryClient();
    return useMutation({
        mutationFn: (keyId: number) =>
            apiRequest<KeyHealthState>(`/api/v1/channel/key/${keyId}/reset-health`, { method: 'POST' }),
        onSuccess: (state) => {
            queryClient.setQueryData<ChannelKeyRuntime[]>(channelHealthQueryKey(state.channel_id),
                (current) => applyKeyHealthUpdate(current, state));
            queryClient.invalidateQueries({ queryKey: ['channels', 'stats'] });
            queryClient.invalidateQueries({ queryKey: ['groups'] });
        },
    });
}

/**
 * 获取单个渠道完整配置 Hook, 供编辑表单打开时读取; id 为空时不发请求。
 * 不随统计一并取回: 整份配置带着路径、代理与凭据明文, 只有正在编辑的那一个渠道用得上。
 *
 * @example
 * const { data: detail } = useChannelDetail(channelId);
 */
export function useChannelDetail(id?: number) {
    return useQuery({
        queryKey: ['channels', 'detail', id],
        queryFn: () => apiRequest<ChannelDetail>(`/api/v1/channel/detail/${id}`),
        enabled: id !== undefined,
        refetchOnMount: 'always',
    });
}

/**
 * 创建渠道 Hook；提交整份配置，id 取 0 由后端分配。
 * 授权与凭据、模型在同一请求提交：授权按名称引用两侧，后端在同一事务内解析为主键。
 *
 * @example
 * const createChannel = useCreateChannel();
 *
 * createChannel.mutate({
 *   id: 0,
 *   name: 'OpenAI',
 *   base_url: 'https://api.openai.com',
 *   keys: [{ id: 0, name: 'default', key: 'sk-xxx', enabled: true }],
 *   models: [{ name: 'gpt-4o', protocols: Protocol.OpenAIResponse }],
 *   grants: [{ model_name: 'gpt-4o', key_name: 'default' }],
 *   // ...其余配置字段
 * });
 */
export function useCreateChannel() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: (data: ChannelDetail) =>
            apiRequest<ChannelDetail>('/api/v1/channel/create', { method: 'POST', body: data }),
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: ['channels'] });
            queryClient.invalidateQueries({ queryKey: modelListQueryOptions.queryKey });
            queryClient.invalidateQueries({ queryKey: ['groups'] });
        },
    });
}

/**
 * 更新渠道 Hook；提交整份配置，整体替换。
 * keys、models 和 grants 提交即覆盖：未列出的凭据和模型会被删除并级联删除其授权。
 * models 的 protocols 不能为 0 或含未定义位，名称也必须属于同一渠道，否则后端整单拒绝。
 *
 * @example
 * const updateChannel = useUpdateChannel();
 *
 * updateChannel.mutate({ ...detail, enabled: false });
 */
export function useUpdateChannel() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: (data: ChannelDetail) =>
            apiRequest<ChannelDetail>('/api/v1/channel/update', { method: 'POST', body: data }),
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: ['channels'] });
            queryClient.invalidateQueries({ queryKey: modelListQueryOptions.queryKey });
            queryClient.invalidateQueries({ queryKey: ['groups'] });
        },
    });
}

/**
 * 删除渠道 Hook
 * 
 * @example
 * const deleteChannel = useDeleteChannel();
 * 
 * deleteChannel.mutate(1); // 删除 ID 为 1 的渠道
 */
export function useDeleteChannel() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: (id: number) =>
            apiRequest<null>(`/api/v1/channel/delete/${id}`, { method: 'DELETE' }),
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: ['channels'] });
            queryClient.invalidateQueries({ queryKey: modelListQueryOptions.queryKey });
            queryClient.invalidateQueries({ queryKey: ['groups'] });
        },
    });
}

/**
 * 启用/禁用渠道 Hook
 * 
 * @example
 * const enableChannel = useEnableChannel();
 * 
 * enableChannel.mutate({ id: 1, enabled: true }); // 启用 ID 为 1 的渠道
 * enableChannel.mutate({ id: 1, enabled: false }); // 禁用 ID 为 1 的渠道
 */
export function useEnableChannel() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: (data: { id: number; enabled: boolean }) =>
            apiRequest<null>('/api/v1/channel/enable', { method: 'POST', body: data }),
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: ['channels'] });
            // 渠道启停会改变其授权在分组内的可用性，成员列表要跟着刷新。
            queryClient.invalidateQueries({ queryKey: ['groups'] });
        },
    });
}

/**
 * 获取渠道模型列表 Hook
 *
 * @example
 * const fetchModel = useFetchModel();
 *
 * fetchModel.mutate({
 *   channel: { base_url: 'https://api.openai.com', openai_response_path: '/v1/responses', ... },
 *   key: 'sk-xxx',
 * });
 *
 * // 在 onSuccess 中获取模型列表
 * fetchModel.data // [{ name: 'gpt-4o', protocols: 4 }, ...]
 */
export function useFetchModel() {
    return useMutation({
        mutationFn: (data: FetchModelRequest) => fetchChannelModels(data),
    });
}

export function fetchChannelModels(data: FetchModelRequest, signal?: AbortSignal) {
    return apiRequest<FetchModel[]>('/api/v1/channel/fetch-model', { method: 'POST', body: data, signal });
}
