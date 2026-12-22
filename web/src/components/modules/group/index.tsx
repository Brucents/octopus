import { useMemo } from 'react';
import { ArrowDownZA, ArrowUpAZ, Loader2 } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { GroupCard } from './Card';
import { CreateDialogContent } from './Create';
import { useRuntimeClock } from './MemberStatus';
import { getGroupRuntimeDeadline } from './utils';
import { useGroupList } from '@/api/group';
import { PageActions, usePageActionsStore } from '@/components/common/PageActions';
import { VirtualizedGrid } from '@/components/common/VirtualizedGrid';
import { Button } from '@/components/ui/button';

// GroupActions 向稳定顶栏提供分组页面的搜索、视图选项和创建入口。
export function GroupActions() {
    const t = useTranslations('toolbar');
    const searchTerm = usePageActionsStore((state) => state.searchTerms.group || '');
    const sortOrder = usePageActionsStore((state) => state.sortOrders.group === 'desc' ? 'desc' : 'asc');
    const filter = usePageActionsStore((state) => state.groupFilter);
    const setSearchTerm = usePageActionsStore((state) => state.setSearchTerm);
    const setSort = usePageActionsStore((state) => state.setSort);
    const setFilter = usePageActionsStore((state) => state.setGroupFilter);

    return (
        <PageActions
            searchTerm={searchTerm}
            onSearchTermChange={(value) => setSearchTerm('group', value)}
            sortOptions={[
                { value: 'asc', label: t('popover.nameAsc'), icon: ArrowUpAZ },
                { value: 'desc', label: t('popover.nameDesc'), icon: ArrowDownZA },
            ]}
            sortValue={sortOrder}
            onSortChange={(value) => {
                if (value === 'asc' || value === 'desc') setSort('group', value);
            }}
            filterOptions={[
                { value: 'all', label: t('popover.filter.group.all') },
                { value: 'with-members', label: t('popover.filter.group.withMembers') },
                { value: 'empty', label: t('popover.filter.group.empty') },
            ]}
            filterValue={filter}
            onFilterChange={(value) => {
                if (value === 'all' || value === 'with-members' || value === 'empty') setFilter(value);
            }}
        >
            <CreateDialogContent />
        </PageActions>
    );
}

// Group 渲染分组列表正文。
export function Group() {
    const tCommon = useTranslations('common');
    const { data: groups, isLoading, isError, refetch } = useGroupList(true, true);
    const runtimeNow = useRuntimeClock(groups);
    const searchTerm = usePageActionsStore((state) => state.searchTerms.group || '');
    const sortOrder = usePageActionsStore((state) => state.sortOrders.group === 'desc' ? 'desc' : 'asc');
    const filter = usePageActionsStore((state) => state.groupFilter);

    const sortedGroups = useMemo(() => {
        if (!groups) return [];
        return [...groups].sort((a, b) =>
            sortOrder === 'asc' ? a.name.localeCompare(b.name) : b.name.localeCompare(a.name)
        );
    }, [groups, sortOrder]);

    const visibleGroups = useMemo(() => {
        const term = searchTerm.toLowerCase().trim();
        const byName = !term ? sortedGroups : sortedGroups.filter((g) => g.name.toLowerCase().includes(term));

        if (filter === 'with-members') return byName.filter((g) => (g.items?.length || 0) > 0);
        if (filter === 'empty') return byName.filter((g) => (g.items?.length || 0) === 0);

        return byName;
    }, [sortedGroups, searchTerm, filter]);

    if (isLoading && !groups) {
        return (
            <div role="status" className="flex h-full items-center justify-center gap-2 pb-24 text-sm text-muted-foreground md:pb-4">
                <Loader2 className="size-4 animate-spin" />
                <span>{tCommon('loading')}</span>
            </div>
        );
    }

    if (isError && !groups) {
        return (
            <div className="flex h-full flex-col items-center justify-center gap-3 px-4 pb-24 text-center md:pb-4">
                <p className="text-sm text-destructive-text">{tCommon('loadFailed')}</p>
                <Button type="button" variant="outline" size="sm" className="rounded-xl" onClick={() => void refetch()}>
                    {tCommon('retry')}
                </Button>
            </div>
        );
    }

    if (visibleGroups.length === 0) {
        const hasFilters = searchTerm.trim().length > 0 || filter !== 'all';
        return (
            <div className="flex h-full items-center justify-center px-4 pb-24 text-sm text-muted-foreground md:pb-4">
                {hasFilters && (groups?.length ?? 0) > 0 ? tCommon('noMatches') : tCommon('empty')}
            </div>
        );
    }

    return (
        <VirtualizedGrid
            items={visibleGroups}
            columns={{ default: 1, md: 2, lg: 3 }}
            estimateItemHeight={520}
            getItemKey={(group) => group.id}
            renderItem={(group) => {
                const deadline = getGroupRuntimeDeadline(group);
                return <GroupCard group={group} now={deadline > runtimeNow ? runtimeNow : deadline} />;
            }}
        />
    );
}
