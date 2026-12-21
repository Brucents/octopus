import { useEffect, useRef, useState, type Dispatch, type SetStateAction } from 'react';
import { toast } from 'sonner';
import { useTranslations } from 'use-intl';
import { fetchChannelModels, type ChannelKey } from '@/api/channel';
import { grantKey, toChannelConfig, type ChannelFormState } from './state';

// 仅供编辑态使用，不表示 Relay 中的凭据健康。
export type ProbeStatus = {
    status: 'idle' | 'queued' | 'probing' | 'ok' | 'failed' | 'cancelled';
    count?: number;
    error?: string;
};

export type ProbeQueueProgress = {
    running: boolean;
    total: number;
    completed: number;
    succeeded: number;
    failed: number;
};

export type ModelProbeController = ReturnType<typeof useModelProbe>;

type FormSetter = Dispatch<SetStateAction<ChannelFormState>>;
type MapSetter = Dispatch<SetStateAction<Record<string, ProbeStatus>>>;
type ProgressSetter = Dispatch<SetStateAction<ProbeQueueProgress>>;
type Translator = ReturnType<typeof useTranslations<'channel.form'>>;
type SingleResult = { status: 'ok'; count: number } | { status: 'failed'; error: string };

type ProbeTask = {
    session: ProbeSession;
    key: ChannelKey;
    controller: AbortController;
    invalidated: boolean;
};

type ProbeSession = {
    queue: ProbeTask[];
    running: Set<ProbeTask>;
    delays: Set<AbortController>;
    activeWorkers: number;
    total: number;
    completed: number;
    succeeded: number;
    failed: number;
    mode: 'single' | 'batch';
    stopped: boolean;
    silent: boolean;
    finalized: boolean;
    lastSingleResult?: SingleResult;
};

const emptyProgress: ProbeQueueProgress = { running: false, total: 0, completed: 0, succeeded: 0, failed: 0 };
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

// ProbeQueueEngine 封装凭据探测队列的并发调度与生命周期取消逻辑，
// 与 React 渲染解耦，确保连续添加、批量导入、替换凭据与手动探测共用同一 FIFO 队列。
class ProbeQueueEngine {
    private active = false;
    private state: ChannelFormState;
    private setState: FormSetter;
    private setProbeMap: MapSetter;
    private setQueueProgress: ProgressSetter;
    private t: Translator;
    private session: ProbeSession | null = null;

    constructor(
        state: ChannelFormState,
        setState: FormSetter,
        setProbeMap: MapSetter,
        setQueueProgress: ProgressSetter,
        t: Translator,
    ) {
        this.state = state;
        this.setState = setState;
        this.setProbeMap = setProbeMap;
        this.setQueueProgress = setQueueProgress;
        this.t = t;
    }

    syncContext(state: ChannelFormState, setState: FormSetter, t: Translator) {
        this.state = state;
        this.setState = setState;
        this.t = t;
    }

    setActive(active: boolean) {
        this.active = active;
        if (!active) {
            this.stop(true);
        }
    }

    enqueueKeys(targets: ChannelKey[]) {
        if (!this.active || !this.state.base_url.trim()) return;
        const valid = targets.filter((item) => item.key.trim() !== '');
        if (valid.length === 0) return;

        let session = this.session;
        if (!session || session.finalized || session.stopped) {
            session = {
                queue: [],
                running: new Set(),
                delays: new Set(),
                activeWorkers: 0,
                total: 0,
                completed: 0,
                succeeded: 0,
                failed: 0,
                mode: valid.length === 1 ? 'single' : 'batch',
                stopped: false,
                silent: false,
                finalized: false,
            };
            this.session = session;
        }

        const queuedNames: string[] = [];
        for (const target of valid) {
            const queuedIndex = session.queue.findIndex((task) => !task.invalidated && task.key.name === target.name);
            if (queuedIndex !== -1) {
                const existing = session.queue[queuedIndex];
                if (existing.key.key === target.key && existing.key.id === target.id) {
                    continue;
                }
                existing.invalidated = true;
                session.queue.splice(queuedIndex, 1);
                session.total = Math.max(0, session.total - 1);
            }

            let duplicatedRunning = false;
            for (const task of session.running) {
                if (task.invalidated || task.key.name !== target.name) continue;
                if (task.key.key === target.key && task.key.id === target.id) {
                    duplicatedRunning = true;
                    break;
                }
                task.invalidated = true;
                task.controller.abort();
                session.total = Math.max(0, session.total - 1);
            }
            if (duplicatedRunning) continue;

            session.queue.push({
                session,
                key: { ...target },
                controller: new AbortController(),
                invalidated: false,
            });
            session.total++;
            queuedNames.push(target.name);
        }

        if (queuedNames.length === 0) {
            if (session.total === 0 && session.activeWorkers === 0) {
                this.session = null;
            }
            return;
        }

        if (session.total > 1) {
            session.mode = 'batch';
        }
        this.setProbeMap((prev) => {
            const next = { ...prev };
            for (const name of queuedNames) next[name] = { status: 'queued' };
            return next;
        });
        this.publishRunningProgress(session);
        this.pump(session);
    }

    enqueueKeyNames(names: string[]) {
        const nameSet = new Set(names);
        const targets = this.state.keys.filter((key) => nameSet.has(key.name) && key.key.trim() !== '');
        this.enqueueKeys(targets);
    }

    stop(silent: boolean) {
        const session = this.session;
        if (!session || session.finalized) return;
        session.stopped = true;
        if (silent) session.silent = true;

        const cancelledNames: string[] = [];
        for (const task of session.queue) {
            if (!task.invalidated) cancelledNames.push(task.key.name);
        }
        session.queue.length = 0;

        for (const task of session.running) {
            if (!task.invalidated) cancelledNames.push(task.key.name);
            task.controller.abort();
        }
        for (const controller of session.delays) {
            controller.abort();
        }

        if (!silent && this.active && cancelledNames.length > 0) {
            this.setProbeMap((prev) => {
                const next = { ...prev };
                for (const name of cancelledNames) {
                    const current = next[name]?.status;
                    if (current === 'queued' || current === 'probing') {
                        next[name] = { status: 'cancelled' };
                    }
                }
                return next;
            });
        }
        this.finalize(session);
    }

    removeKeys(names: string[]) {
        const nameSet = new Set(names);
        const session = this.session;
        if (session && !session.finalized) {
            for (let i = session.queue.length - 1; i >= 0; i--) {
                const task = session.queue[i];
                if (!nameSet.has(task.key.name)) continue;
                if (!task.invalidated) {
                    task.invalidated = true;
                    session.total = Math.max(0, session.total - 1);
                }
                session.queue.splice(i, 1);
            }
            for (const task of session.running) {
                if (!nameSet.has(task.key.name)) continue;
                if (!task.invalidated) {
                    task.invalidated = true;
                    session.total = Math.max(0, session.total - 1);
                }
                task.controller.abort();
            }
            if (session.queue.length === 0) {
                for (const controller of session.delays) controller.abort();
            }
            if (session.queue.length === 0 && session.running.size === 0 && session.activeWorkers === 0) {
                this.finalize(session);
            } else if (this.active) {
                this.publishRunningProgress(session);
            }
        }
        this.setProbeMap((prev) => {
            const next = { ...prev };
            for (const name of names) delete next[name];
            return next;
        });
    }

    renameKey(from: string, to: string, updatedKey: ChannelKey) {
        let shouldRequeue = false;
        const session = this.session;
        if (session && !session.finalized) {
            for (const task of session.queue) {
                if (!task.invalidated && task.key.name === from) {
                    task.key = { ...updatedKey };
                }
            }
            for (const task of session.running) {
                if (!task.invalidated && task.key.name === from) {
                    task.invalidated = true;
                    task.controller.abort();
                    session.total = Math.max(0, session.total - 1);
                    shouldRequeue = true;
                }
            }
        }
        this.setProbeMap((prev) => {
            const next = { ...prev };
            const previous = next[from];
            delete next[from];
            if (previous) {
                next[to] = previous.status === 'probing' ? { status: 'queued' } : previous;
            }
            return next;
        });
        if (shouldRequeue) {
            this.enqueueKeys([updatedKey]);
        }
    }

    resetAll() {
        this.stop(true);
        this.setProbeMap({});
        this.setQueueProgress(emptyProgress);
    }

    clearProgress() {
        this.setQueueProgress(emptyProgress);
    }

    private publishRunningProgress(session: ProbeSession) {
        if (!this.active || this.session !== session) return;
        this.setQueueProgress({
            running: true,
            total: session.total,
            completed: session.completed,
            succeeded: session.succeeded,
            failed: session.failed,
        });
    }

    private pump(session: ProbeSession) {
        while (session.activeWorkers < batchConcurrency && session.queue.length > 0 && !session.stopped && this.active) {
            session.activeWorkers++;
            void this.runWorker(session);
        }
    }

    private async runWorker(session: ProbeSession) {
        try {
            while (!session.stopped && this.active) {
                const task = session.queue.shift();
                if (!task) break;
                if (task.invalidated || task.controller.signal.aborted) continue;

                session.running.add(task);
                if (this.active && !session.stopped) {
                    this.setProbeMap((prev) => task.invalidated ? prev : {
                        ...prev,
                        [task.key.name]: { status: 'probing' },
                    });
                }

                const result = await this.executeTask(task);
                session.running.delete(task);

                if (!task.invalidated && !session.stopped && !session.finalized) {
                    if (result.status === 'ok') {
                        session.succeeded++;
                        session.completed++;
                        if (session.mode === 'single') session.lastSingleResult = result;
                    } else if (result.status === 'failed') {
                        session.failed++;
                        session.completed++;
                        if (session.mode === 'single') session.lastSingleResult = result;
                    }
                    this.publishRunningProgress(session);
                }

                // 每次请求之间留出间隔, 避免并发探测触发上游限流。
                if (!session.stopped && this.active && session.queue.length > 0) {
                    const delayController = new AbortController();
                    session.delays.add(delayController);
                    await delay(requestDelayMs, delayController.signal);
                    session.delays.delete(delayController);
                }
            }
        } finally {
            session.activeWorkers--;
            if (!session.stopped && !session.finalized && this.active) {
                if (session.queue.length > 0) {
                    this.pump(session);
                } else if (session.activeWorkers === 0) {
                    this.finalize(session);
                }
            }
        }
    }

    private async executeTask(task: ProbeTask) {
        const { key, controller, session } = task;
        if (task.invalidated || controller.signal.aborted || session.stopped || !this.active) {
            return { status: 'cancelled' as const };
        }
        const trimmedKey = key.key.trim();
        try {
            const fetched = await fetchChannelModels(
                { channel: toChannelConfig(this.state), key: trimmedKey },
                controller.signal,
            );
            if (controller.signal.aborted || task.invalidated || session.stopped || !this.active) {
                return { status: 'cancelled' as const };
            }
            if (fetched.length === 0) throw new Error(this.t('modelRefreshEmpty'));
            this.setState((prev) => {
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
            this.setProbeMap((prev) => task.invalidated || session.stopped ? prev : {
                ...prev,
                [key.name]: { status: 'ok', count: fetched.length },
            });
            return { status: 'ok' as const, count: fetched.length };
        } catch (error) {
            if (controller.signal.aborted || task.invalidated || session.stopped || !this.active) {
                return { status: 'cancelled' as const };
            }
            const message = (error instanceof Error ? error.message : String(error))
                .replaceAll(trimmedKey, '[redacted]').replace(/\s+/g, ' ').slice(0, 240);
            this.setProbeMap((prev) => task.invalidated || session.stopped ? prev : {
                ...prev,
                [key.name]: { status: 'failed', error: message },
            });
            return { status: 'failed' as const, error: message };
        }
    }

    private finalize(session: ProbeSession) {
        if (session.finalized) return;
        session.finalized = true;
        if (this.session === session) {
            this.session = null;
        }
        if (!this.active) return;
        if (session.total <= 0) {
            this.setQueueProgress(emptyProgress);
            return;
        }
        this.setQueueProgress({
            running: false,
            total: session.total,
            completed: session.completed,
            succeeded: session.succeeded,
            failed: session.failed,
        });
        if (session.silent) return;
        if (session.stopped) {
            toast.warning(this.t('batchProbeStopped', {
                succeeded: session.succeeded,
                failed: session.failed,
            }));
            return;
        }
        if (session.mode === 'single' && session.total === 1 && session.lastSingleResult) {
            const result = session.lastSingleResult;
            if (result.status === 'ok') {
                toast.success(this.t('modelRefreshSuccess', { count: result.count }));
            } else if (result.error === this.t('modelRefreshEmpty')) {
                toast.warning(this.t('modelRefreshEmpty'));
            } else {
                toast.error(this.t('modelRefreshFailed'), { description: result.error });
            }
            return;
        }
        const message = this.t('batchProbeComplete', {
            succeeded: session.succeeded,
            failed: session.failed,
        });
        if (session.failed > 0) toast.warning(message);
        else toast.success(message);
    }
}

// useModelProbe 挂载在渠道表单整个生命周期内，统一调度单个新增、替换、批量导入和手动探测。
// 切换表单步骤不会中断队列；关闭弹窗时静默取消全部运行中与排队中的任务。
export function useModelProbe(enabled: boolean, state: ChannelFormState, setState: FormSetter) {
    const t = useTranslations('channel.form');
    const [probeMap, setProbeMap] = useState<Record<string, ProbeStatus>>({});
    const [queueProgress, setQueueProgress] = useState<ProbeQueueProgress>(emptyProgress);
    const engineRef = useRef<ProbeQueueEngine | null>(null);

    const getEngine = () => {
        if (!engineRef.current) {
            engineRef.current = new ProbeQueueEngine(state, setState, setProbeMap, setQueueProgress, t);
        }
        return engineRef.current;
    };

    useEffect(() => {
        getEngine().syncContext(state, setState, t);
    });

    // 关闭弹窗或卸载表单时立刻静默取消全部队列任务。
    useEffect(() => {
        const engine = getEngine();
        engine.setActive(enabled);
        return () => {
            engine.setActive(false);
        };
        // eslint-disable-next-line react-hooks/exhaustive-deps -- 仅随弹窗开关与卸载控制任务队列生命周期
    }, [enabled]);

    return {
        enqueueKeys: (targets: ChannelKey[]) => getEngine().enqueueKeys(targets),
        enqueueKeyNames: (names: string[]) => getEngine().enqueueKeyNames(names),
        stopAll: () => getEngine().stop(false),
        resetAll: () => getEngine().resetAll(),
        probeMap,
        queueProgress,
        isProbing: queueProgress.running,
        renameProbeKey: (from: string, to: string, updatedKey: ChannelKey) => getEngine().renameKey(from, to, updatedKey),
        removeProbeKeys: (names: string[]) => getEngine().removeKeys(names),
        clearQueueProgress: () => getEngine().clearProgress(),
    };
}
