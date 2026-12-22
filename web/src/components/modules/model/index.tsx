import { useMemo } from 'react';
import { ArrowDownZA, ArrowUpAZ, Loader2 } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { useModelList } from '@/api/model';
import { PageActions, usePageActionsStore } from '@/components/common/PageActions';
import { Button } from '@/components/ui/button';
import { ModelItem } from './Item';
import { CreateDialogContent } from './Create';
import { VirtualizedGrid } from '@/components/common/VirtualizedGrid';

// ModelActions 向稳定顶栏提供模型页面的搜索、视图选项和创建入口。
export function ModelActions() {
    const t = useTranslations('toolbar');
    const searchTerm = usePageActionsStore((state) => state.searchTerms.model || '');
    const layout = usePageActionsStore((state) => state.layouts.model || 'grid');
    const sortOrder = usePageActionsStore((state) => state.sortOrders.model === 'desc' ? 'desc' : 'asc');
    const filter = usePageActionsStore((state) => state.modelFilter);
    const setSearchTerm = usePageActionsStore((state) => state.setSearchTerm);
    const setLayout = usePageActionsStore((state) => state.setLayout);
    const setSort = usePageActionsStore((state) => state.setSort);
    const setFilter = usePageActionsStore((state) => state.setModelFilter);

    return (
        <PageActions
            searchTerm={searchTerm}
            onSearchTermChange={(value) => setSearchTerm('model', value)}
            layout={layout}
            onLayoutChange={(value) => setLayout('model', value)}
            sortOptions={[
                { value: 'asc', label: t('popover.nameAsc'), icon: ArrowUpAZ },
                { value: 'desc', label: t('popover.nameDesc'), icon: ArrowDownZA },
            ]}
            sortValue={sortOrder}
            onSortChange={(value) => {
                if (value === 'asc' || value === 'desc') setSort('model', value);
            }}
            filterOptions={[
                { value: 'all', label: t('popover.filter.model.all') },
                { value: 'priced', label: t('popover.filter.model.priced') },
                { value: 'free', label: t('popover.filter.model.free') },
            ]}
            filterValue={filter}
            onFilterChange={(value) => {
                if (value === 'all' || value === 'priced' || value === 'free') setFilter(value);
            }}
        >
            <CreateDialogContent />
        </PageActions>
    );
}

// Model 渲染模型列表正文。
export function Model() {
    const tCommon = useTranslations('common');
    const { data: models, isLoading, isError, refetch } = useModelList();
    const searchTerm = usePageActionsStore((state) => state.searchTerms.model || '');
    const layout = usePageActionsStore((state) => state.layouts.model || 'grid');
    const sortOrder = usePageActionsStore((state) => state.sortOrders.model === 'desc' ? 'desc' : 'asc');
    const filter = usePageActionsStore((state) => state.modelFilter);

    const sortedModels = useMemo(() => {
        if (!models) return [];
        return [...models].sort((a, b) =>
            sortOrder === 'asc' ? a.name.localeCompare(b.name) : b.name.localeCompare(a.name)
        );
    }, [models, sortOrder]);

    const visibleModels = useMemo(() => {
        const term = searchTerm.toLowerCase().trim();
        const byName = !term ? sortedModels : sortedModels.filter((m) => m.name.toLowerCase().includes(term));
        const hasPricing = (model: (typeof byName)[number]) =>
            model.input + model.output + model.cache_read + model.cache_write > 0;

        if (filter === 'priced') {
            return byName.filter(hasPricing);
        }
        if (filter === 'free') {
            return byName.filter((m) => !hasPricing(m));
        }

        return byName;
    }, [sortedModels, searchTerm, filter]);

    if (isLoading && !models) {
        return (
            <div role="status" className="flex h-full items-center justify-center gap-2 pb-24 text-sm text-muted-foreground md:pb-4">
                <Loader2 className="size-4 animate-spin" />
                <span>{tCommon('loading')}</span>
            </div>
        );
    }

    if (isError && !models) {
        return (
            <div className="flex h-full flex-col items-center justify-center gap-3 px-4 pb-24 text-center md:pb-4">
                <p className="text-sm text-destructive-text">{tCommon('loadFailed')}</p>
                <Button type="button" variant="outline" size="sm" className="rounded-xl" onClick={() => void refetch()}>
                    {tCommon('retry')}
                </Button>
            </div>
        );
    }

    if (visibleModels.length === 0) {
        const hasFilters = searchTerm.trim().length > 0 || filter !== 'all';
        return (
            <div className="flex h-full items-center justify-center px-4 pb-24 text-sm text-muted-foreground md:pb-4">
                {hasFilters && (models?.length ?? 0) > 0 ? tCommon('noMatches') : tCommon('empty')}
            </div>
        );
    }

    return (
        <VirtualizedGrid
            items={visibleModels}
            layout={layout}
            columns={{ default: 1, md: 2, lg: 3 }}
            estimateItemHeight={112}
            getItemKey={(model) => `model-${model.name}`}
            renderItem={(model) => <ModelItem model={model} layout={layout} />}
        />
    );
}
