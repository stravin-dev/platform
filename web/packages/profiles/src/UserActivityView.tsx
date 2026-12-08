import { useMemo, useState } from "react";
import {
  Badge,
  Button,
  EmptyState,
  FilterSidebar,
  ListCard,
  SectionHeader,
  TwoColumnFilterLayout,
  type ContributionDayView,
  type RepositoryItem,
  type UserContributionsView,
} from "@stravin/ui";
import { ContributionHeatmap } from "./ContributionHeatmap";

export type ActivityEventFilter = "all" | "commits" | "prs" | "reviews" | "issues";
export type ActivityTimeRange = "7d" | "30d" | "90d" | "1y";

export interface UserActivityViewProps {
  username: string;
  contributions: UserContributionsView | null;
  repos?: readonly RepositoryItem[];
  onSelectRepo?: (repo: RepositoryItem) => void;
}

interface EventFilterDef {
  id: ActivityEventFilter;
  label: string;
  heading: string;
}

const EVENT_FILTERS: readonly EventFilterDef[] = [
  { id: "all", label: "All", heading: "All activity" },
  { id: "commits", label: "Commits", heading: "Commits" },
  { id: "prs", label: "Pull Requests", heading: "Pull Requests" },
  { id: "reviews", label: "Reviews", heading: "Reviews" },
  { id: "issues", label: "Issues", heading: "Issues" },
];

const TIME_RANGES: readonly { id: ActivityTimeRange; label: string; days: number }[] = [
  { id: "7d", label: "7d", days: 7 },
  { id: "30d", label: "30d", days: 30 },
  { id: "90d", label: "90d", days: 90 },
  { id: "1y", label: "1y", days: 365 },
];

function parseDayUtc(day: string): number {
  const ts = Date.parse(`${day}T00:00:00Z`);
  return Number.isNaN(ts) ? 0 : ts;
}

function eventCountFor(day: ContributionDayView, filter: ActivityEventFilter): number {
  switch (filter) {
    case "all":
      return day.total_count;
    case "commits":
      return day.commit_count;
    case "prs":
      return day.pr_count + day.merge_count;
    case "reviews":
      return day.review_count;
    case "issues":
      return 0;
  }
}

export function UserActivityView({
  username,
  contributions,
  repos = [],
  onSelectRepo,
}: UserActivityViewProps) {
  const [eventFilter, setEventFilter] = useState<ActivityEventFilter>("all");
  const [timeRange, setTimeRange] = useState<ActivityTimeRange>("1y");

  const activeDays = useMemo(
    () =>
      (contributions?.days ?? [])
        .filter((d) => d.total_count > 0)
        .sort((a, b) => b.day.localeCompare(a.day)),
    [contributions],
  );

  const referenceTs = useMemo(() => {
    if (contributions?.to) {
      const parsed = parseDayUtc(contributions.to.slice(0, 10));
      if (parsed > 0) return parsed;
    }
    if (activeDays.length > 0) {
      return parseDayUtc(activeDays[0]!.day);
    }
    return Date.now();
  }, [activeDays, contributions?.to]);

  const rangeDays = useMemo(() => {
    const def = TIME_RANGES.find((r) => r.id === timeRange) ?? TIME_RANGES[3]!;
    const cutoff = referenceTs - def.days * 86_400_000;
    return activeDays.filter((d) => parseDayUtc(d.day) >= cutoff);
  }, [activeDays, referenceTs, timeRange]);

  const eventCounts = useMemo<Record<ActivityEventFilter, number>>(() => {
    const counts: Record<ActivityEventFilter, number> = {
      all: 0,
      commits: 0,
      prs: 0,
      reviews: 0,
      issues: 0,
    };
    for (const day of rangeDays) {
      if (day.total_count > 0) counts.all += 1;
      if (day.commit_count > 0) counts.commits += 1;
      if (day.pr_count + day.merge_count > 0) counts.prs += 1;
      if (day.review_count > 0) counts.reviews += 1;
    }
    return counts;
  }, [rangeDays]);

  const filteredDays = useMemo(
    () => rangeDays.filter((d) => eventCountFor(d, eventFilter) > 0),
    [eventFilter, rangeDays],
  );

  const hasActiveFilters = eventFilter !== "all" || timeRange !== "1y";

  const resetFilters = () => {
    setEventFilter("all");
    setTimeRange("1y");
  };

  const activeFilterDef =
    EVENT_FILTERS.find((f) => f.id === eventFilter) ?? EVENT_FILTERS[0]!;

  const primaryRepo = repos[0];

  return (
    <TwoColumnFilterLayout
      ariaLabel="User activity"
      sidebarTitle="Activity filters"
      sidebar={
        <FilterSidebar
          ariaLabel="Activity filters"
          data-testid="activity-filter-sidebar"
          activeId={eventFilter}
          onSelect={(id) => setEventFilter(id as ActivityEventFilter)}
          groups={[
            {
              label: "Event type",
              items: EVENT_FILTERS.map((item) => ({
                id: item.id,
                label: item.label,
                count: eventCounts[item.id],
              })),
            },
          ]}
          footer={
            <div className="space-y-1.5 border-t border-border-subtle pt-4">
              <p className="px-3 text-[11px] font-semibold uppercase tracking-wider text-text-muted">
                Time range
              </p>
              <div
                role="group"
                aria-label="Time range"
                data-testid="activity-time-range"
                className="grid grid-cols-4 gap-1 px-1"
              >
                {TIME_RANGES.map((range) => {
                  const active = timeRange === range.id;
                  return (
                    <button
                      key={range.id}
                      type="button"
                      aria-pressed={active}
                      onClick={() => setTimeRange(range.id)}
                      className={`cursor-pointer rounded-md border px-2 py-1 text-center font-mono text-xs transition-colors ${
                        active
                          ? "border-accent-fg/40 bg-accent-fg-subtle font-semibold text-text-primary"
                          : "border-transparent text-text-muted hover:bg-surface-elevated/50 hover:text-text-primary"
                      }`}
                    >
                      {range.label}
                    </button>
                  );
                })}
              </div>
            </div>
          }
        />
      }
    >
      <div className="min-w-0 space-y-4">
        <SectionHeader
          testId="activity-header-row"
          headingTestId="activity-section-heading"
          title={activeFilterDef.heading}
          actions={
            <Badge variant="neutral">Last {timeRange}</Badge>
          }
        />

        <ContributionHeatmap
          totalContributions={contributions?.total_contributions ?? 0}
          days={contributions?.days ?? []}
          from={contributions?.from}
          to={contributions?.to}
        />

        <ListCard
          ariaLabel="Contribution activity stream"
          testId="activity-stream-card"
          headerTestId="activity-stream-header"
          headerLeft={
            <>
              <span className="text-xs font-semibold text-text-primary">
                {filteredDays.length} active {filteredDays.length === 1 ? "day" : "days"}
              </span>
              {hasActiveFilters && (
                <Button size="sm" variant="ghost" onClick={resetFilters}>
                  Clear filters
                </Button>
              )}
            </>
          }
          headerRight={
            <span className="font-mono text-xs text-text-muted">@{username}</span>
          }
        >
          {filteredDays.length === 0 ? (
            <div className="p-6">
              <EmptyState
                title={hasActiveFilters ? "No matching activity" : "No recent activity"}
                description={
                  hasActiveFilters
                    ? "Try expanding the time range or switching event types."
                    : "Commits, pull requests, reviews, and Gate merges will appear here."
                }
                action={
                  hasActiveFilters ? (
                    <Button size="sm" variant="ghost" onClick={resetFilters}>
                      Clear filters
                    </Button>
                  ) : undefined
                }
              />
            </div>
          ) : (
            <ul className="divide-y divide-border-subtle">
              {filteredDays.map((day) => {
                const count = eventCountFor(day, eventFilter);
                return (
                  <li
                    key={day.day}
                    data-testid={`activity-day-${day.day}`}
                    className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 text-xs transition-colors hover:bg-surface-elevated/40"
                  >
                    <div className="min-w-0 space-y-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <time
                          dateTime={day.day}
                          className="font-mono font-semibold text-text-primary"
                        >
                          {day.day}
                        </time>
                        {primaryRepo && (
                          <button
                            type="button"
                            onClick={() => onSelectRepo?.(primaryRepo)}
                            className="cursor-pointer rounded border border-border-subtle bg-canvas px-1.5 py-0.5 font-mono text-[11px] text-glacier-mint hover:border-strata-teal/60 hover:underline"
                          >
                            {primaryRepo.full_name || `${primaryRepo.owner_slug}/${primaryRepo.name}`}
                          </button>
                        )}
                      </div>
                      <div className="flex flex-wrap items-center gap-1.5 text-text-muted">
                        {day.commit_count > 0 && (
                          <Badge variant="neutral">
                            {day.commit_count} commit{day.commit_count === 1 ? "" : "s"}
                          </Badge>
                        )}
                        {day.pr_count > 0 && (
                          <Badge variant="review">
                            {day.pr_count} PR{day.pr_count === 1 ? "" : "s"}
                          </Badge>
                        )}
                        {day.review_count > 0 && (
                          <Badge variant="core">
                            {day.review_count} review{day.review_count === 1 ? "" : "s"}
                          </Badge>
                        )}
                        {day.merge_count > 0 && (
                          <Badge variant="success">
                            {day.merge_count} Gate merge{day.merge_count === 1 ? "" : "s"}
                          </Badge>
                        )}
                      </div>
                    </div>
                    <Badge variant="core">
                      {count} {eventFilter === "all" ? "contributions" : activeFilterDef.label.toLowerCase()}
                    </Badge>
                  </li>
                );
              })}
            </ul>
          )}
        </ListCard>
      </div>
    </TwoColumnFilterLayout>
  );
}
