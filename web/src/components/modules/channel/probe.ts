import { useEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react';
import { toast } from 'sonner';
import { useTranslations } from 'use-intl';
import { fetchChannelModels, type ChannelKey } from '@/api/channel';
import { grantKey, toChannelConfig, type ChannelFormState } from './state';

// 仅供编辑态使用，不表示 Relay 中的凭据健康。
export type ProbeStatus = {
    status: 'idle' | 'probing' | 'ok' | 'failed';
    count?: number;
    error?: string;
};

type FormSetter = Dispatch<SetStateAction<ChannelFormState>>;
type ProbeTask = { key: ChannelKey; controller: AbortController; invalidated: boolean };
type BatchProgress = { running: boolean; total: number; completed: number; succeeded: number; failed: number };
type Batch = { controller: AbortController; tasks: ProbeTask[]; silent: boolean };
const emptyProgress: BatchProgress = { running: false, total: 0, completed: 0, succeeded: 0, failed: 0 };
const batchConcurrency = 3;
const requestDelayMs = 500;

function delay(ms: number, signal: AbortSignal) {
    return new Promise<void>((resolve) => {
        if (signal.aborted) {
            resolve();
            return;
        }
        const timer = setTimeout(() => {
            signal.removeEventListener('abort', onAbort);
            resolve();
        }, ms);
        const onAbort = () => {
            clearTimeout(timer);
            resolve();
        };
        signal.addEventListener('abort', onAbort, { once: true });
    });
}

export function useModelProbe(enabled = true) {
    const t = useTranslations('channel.form');
    const [probeMap, setProbeMap] = useState<Record<string, ProbeStatus>>({});
    const [batchProgress, setBatchProgress] = useState<BatchProgress>(emptyProgress);
    const tasks = useRef(new Set<ProbeTask>());
    const batch = useRef<Batch | null>(null);
    const active = useRef(false);

    // 关闭弹窗或离开凭据步骤时立刻取消，包括队列中尚未开始的请求。
    useEffect(() => {
        active.current = enabled;
        const activeTasks = tasks.current;
        return () => {
            active.current = false;
            if (batch.current) {
                batch.current.silent = true;
                batch.current.controller.abort();
            }
            for (const task of activeTasks) task.controller.abort();
        };
    }, [enabled]);

    const run = async (state: ChannelFormState, setState: FormSetter, task: ProbeTask) => {
        const { key, controller } = task;
        if (task.invalidated || controller.signal.aborted) return { status: 'cancelled' as const };
        try {
            const fetched = await fetchChannelModels({ channel: toChannelConfig(state), key: key.key.trim() }, controller.signal);
            if (controller.signal.aborted || task.invalidated || !active.current) return { status: 'cancelled' as const };
            if (fetched.length === 0) throw new Error(t('modelRefreshEmpty'));
            setState((prev) => {
                // 名称、ID 与凭据值均须匹配。改名、删除、重新创建或替换凭据后，旧结果不能写入授权。
                if (controller.signal.aborted || task.invalidated || !prev.keys.some((current) =>
                    current.id === key.id && current.name === key.name && current.key === key.key)) return prev;
                const existingModels = new Set(prev.models);
                const models = new Set(prev.models);
                const modelProtocols = new Map(prev.modelProtocols);
                const grants = new Set(prev.grants);
                for (const { name, protocols } of fetched) {
                    const existed = existingModels.has(name);
                    models.add(name);
                    // 协议优先级: 渠道显式声明 > 模型已有配置 > 新增模型探测结果。
                    if (prev.protocols !== 0) {
                        modelProtocols.set(name, prev.protocols);
                    } else if (!existed) {
                        modelProtocols.set(name, protocols);
                    }
                    grants.add(grantKey(name, key.name));
                }
                return { ...prev, models: [...models], modelProtocols, grants };
            });
            setProbeMap((prev) => task.invalidated ? prev : { ...prev, [key.name]: { status: 'ok', count: fetched.length } });
            return { status: 'ok' as const, count: fetched.length };
        } catch (error) {
            if (controller.signal.aborted || task.invalidated || !active.current) return { status: 'cancelled' as const };
            const message = (error instanceof Error ? error.message : String(error))
                .replaceAll(key.key.trim(), '[redacted]').replace(/\s+/g, ' ').slice(0, 240);
            setProbeMap((prev) => task.invalidated ? prev : { ...prev, [key.name]: { status: 'failed', error: message } });
            return { status: 'failed' as const, error: message };
        }
    };

    const probe = async (state: ChannelFormState, setState: FormSetter, keyName: string) => {
        if (!enabled || batch.current || tasks.current.size > 0 || !state.base_url.trim()) return;
        const key = state.keys.find((item) => item.name === keyName && item.key.trim());
        if (!key) return;
        const task: ProbeTask = { key: { ...key }, controller: new AbortController(), invalidated: false };
        tasks.current.add(task);
        setProbeMap((prev) => ({ ...prev, [keyName]: { status: 'probing' } }));
        try {
            const result = await run(state, setState, task);
            if (result.status === 'ok') toast.success(t('modelRefreshSuccess', { count: result.count }));
            else if (result.status === 'failed') {
                if (result.error === t('modelRefreshEmpty')) toast.warning(t('modelRefreshEmpty'));
                else toast.error(t('modelRefreshFailed'), { description: result.error });
            }
        } finally {
            tasks.current.delete(task);
        }
    };

    const startBatch = async (state: ChannelFormState, setState: FormSetter, keyNames: string[]) => {
        if (!enabled || batch.current || tasks.current.size > 0 || !state.base_url.trim()) return;
        const names = new Set(keyNames);
        const targets = state.keys.filter((key) => names.has(key.name) && key.key.trim());
        if (targets.length === 0) return;
        const current: Batch = {
            controller: new AbortController(),
            tasks: targets.map((key) => ({ key: { ...key }, controller: new AbortController(), invalidated: false })),
            silent: false,
        };
        batch.current = current;
        const progress: BatchProgress = { ...emptyProgress, running: true, total: targets.length };
        setBatchProgress({ ...progress });
        setProbeMap((prev) => {
            const next = { ...prev };
            for (const key of targets) next[key.name] = { status: 'probing' };
            return next;
        });
        const abortTasks = () => current.tasks.forEach((task) => task.controller.abort());
        current.controller.signal.addEventListener('abort', abortTasks, { once: true });
        let cursor = 0;
        const worker = async () => {
            while (!current.controller.signal.aborted && cursor < current.tasks.length) {
                const task = current.tasks[cursor++];
                tasks.current.add(task);
                const result = await run(state, setState, task);
                tasks.current.delete(task);
                if (result.status === 'ok') { progress.succeeded++; progress.completed++; }
                else if (result.status === 'failed') { progress.failed++; progress.completed++; }
                if (active.current && batch.current === current) setBatchProgress({ ...progress });
                // 每次请求之间留出间隔, 避免并发探测触发上游限流。
                if (!current.controller.signal.aborted && cursor < current.tasks.length) {
                    await delay(requestDelayMs, current.controller.signal);
                }
            }
        };
        await Promise.all(Array.from({ length: Math.min(batchConcurrency, targets.length) }, worker));
        current.controller.signal.removeEventListener('abort', abortTasks);
        if (batch.current !== current) return;
        batch.current = null;
        if (!active.current) return;
        setBatchProgress({ ...progress, running: false });
        setProbeMap((prev) => {
            const next = { ...prev };
            for (const task of current.tasks) {
                if (!task.invalidated && next[task.key.name]?.status === 'probing') next[task.key.name] = { status: 'idle' };
            }
            return next;
        });
        if (!current.silent) {
            const message = t(current.controller.signal.aborted ? 'batchProbeStopped' : 'batchProbeComplete', {
                succeeded: progress.succeeded, failed: progress.failed,
            });
            if (progress.failed > 0 || current.controller.signal.aborted) toast.warning(message);
            else toast.success(message);
        }
    };

    const stopBatch = () => batch.current?.controller.abort();

    // 修改身份时连尚未开始的任务一起失效；已完成的记录可随改名保留。
    const invalidateTasks = (names: Set<string>) => {
        const pending = [...tasks.current, ...(batch.current?.tasks ?? [])];
        for (const task of pending) {
            if (!names.has(task.key.name)) continue;
            task.invalidated = true;
            task.controller.abort();
        }
    };

    const renameProbeKey = (from: string, to: string) => {
        invalidateTasks(new Set([from]));
        setProbeMap((prev) => {
            const next = { ...prev };
            const previous = next[from];
            delete next[from];
            if (previous) next[to] = previous.status === 'probing' ? { status: 'idle' } : previous;
            return next;
        });
    };

    const removeProbeKeys = (names: string[]) => {
        invalidateTasks(new Set(names));
        setProbeMap((prev) => {
            const next = { ...prev };
            for (const name of names) delete next[name];
            return next;
        });
    };

    return {
        probe, startBatch, stopBatch, probeMap, batchProgress, renameProbeKey, removeProbeKeys,
        clearBatchProgress: () => setBatchProgress(emptyProgress),
    };
}
