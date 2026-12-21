import type { ChannelDetail } from '@/api/channel';

// ChannelFormState 是渠道表单的全部可编辑内容。
// 保留已有凭据的主键；模型持有协议位，授权只表达模型与凭据的可用关系。
export type ChannelFormState = {
    revision: number;
    name: string;
    dialect: ChannelDetail['dialect'];
    protocols: number; // 渠道声明的上游协议位掩码；0 表示自动探测。
    base_url: string;
    enabled: boolean;
    proxy: boolean;
    openai_chat_completion_path: string;
    openai_response_path: string;
    anthropic_message_path: string;
    keys: ChannelDetail['keys'];
    models: string[];
    modelProtocols: Map<string, number>; // 键为模型名, 值为 Protocol 位掩码。
    grants: Set<string>; // 元素为 grantKey(模型名, 凭据名)。
    custom_header: ChannelDetail['custom_header'];
    channel_proxy: string;
    param_override: string;
    match_regex: string;
};

// grantKey 生成授权在状态里的键; 分隔符取 \0, 模型名与凭据名都不会含它。
export function grantKey(modelName: string, keyName: string) {
    return `${modelName}\0${keyName}`;
}

// channelFormHeight 是渠道表单与编辑弹窗共用的高度: 两处必须一致, 否则弹窗会把表单底部按钮裁掉。
export const channelFormHeight = 'h-[min(35rem,calc(100vh-10rem))]';

export const emptyFormState: ChannelFormState = {
    revision: 0,
    name: '',
    dialect: 'generic',
    protocols: 0,
    base_url: '',
    enabled: true,
    proxy: false,
    openai_chat_completion_path: '/v1/chat/completions',
    openai_response_path: '/v1/responses',
    anthropic_message_path: '/v1/messages',
    keys: [],
    models: [],
    modelProtocols: new Map(),
    grants: new Set(),
    custom_header: [],
    channel_proxy: '',
    param_override: '',
    match_regex: '',
};

// fromChannel 把渠道完整配置还原为表单状态; 授权读写都按名称, 直接建索引即可。
export function fromChannel(channel: ChannelDetail): ChannelFormState {
    return {
        revision: channel.revision ?? 0,
        name: channel.name,
        dialect: channel.dialect,
        protocols: channel.protocols,
        base_url: channel.base_url,
        enabled: channel.enabled,
        proxy: channel.proxy,
        openai_chat_completion_path: channel.openai_chat_completion_path,
        openai_response_path: channel.openai_response_path,
        anthropic_message_path: channel.anthropic_message_path,
        keys: channel.keys.map((key) => ({ ...key })),
        models: channel.models.map((model) => model.name),
        // 渠道声明了上游协议时，所有模型生效值就是声明值；未声明才展示各模型自己的协议位。
        modelProtocols: new Map(channel.models.map((model) => [model.name, channel.protocols !== 0 ? channel.protocols : model.protocols])),
        grants: new Set(channel.grants.map((grant) => grantKey(grant.model_name, grant.key_name))),
        custom_header: channel.custom_header,
        channel_proxy: channel.channel_proxy,
        param_override: channel.param_override,
        match_regex: channel.match_regex,
    };
}

// toChannelConfig 生成渠道自身的配置字段, 提交与探测共用。
// 探测只用得上其中的地址, 路径, 代理与过滤表达式, 但必须与保存后生效的完全一致, 故由同一处给出。
export function toChannelConfig(state: ChannelFormState) {
    return {
        name: state.name.trim(),
        dialect: state.dialect,
        protocols: state.protocols,
        enabled: state.enabled,
        base_url: state.base_url.trim(),
        openai_chat_completion_path: state.openai_chat_completion_path.trim(),
        openai_response_path: state.openai_response_path.trim(),
        anthropic_message_path: state.anthropic_message_path.trim(),
        proxy: state.proxy,
        custom_header: state.custom_header.filter((h) => h.header_key.trim() && h.header_value !== ''),
        channel_proxy: state.channel_proxy.trim(),
        param_override: state.param_override.trim(),
        match_regex: state.match_regex.trim(),
    };
}

// toChannelDetail 把表单状态还原为提交用的完整配置; 创建时 id 取 0, 由后端分配。
// 读写同构, 提交即全量: 无需与原渠道逐字段比对, 表单本就一次给出完整配置。
export function toChannelDetail(state: ChannelFormState, id: number): ChannelDetail {
    return {
        ...toChannelConfig(state),
        id,
        revision: state.revision,
        keys: state.keys.map((item) => ({ ...item, name: item.name.trim(), key: item.key.trim() })),
        models: state.models.map((name) => ({ name, protocols: state.modelProtocols.get(name) ?? 0 })),
        grants: [...state.grants].map((mapKey) => {
            const [model_name, key_name] = mapKey.split('\0');
            return { model_name, key_name };
        }),
    };
}
