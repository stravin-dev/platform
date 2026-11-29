import type { ContributionDayView } from "@stravin/ui";

export interface ContributionHeatmapProps {
  totalContributions: number;
  days: ContributionDayView[];
  from?: string;
  to?: string;
}

const RAMP_TOKENS = [
  "var(--color-heatmap-0)",
  "var(--color-heatmap-1)",
  "var(--color-heatmap-2)",
  "var(--color-heatmap-3)",
  "var(--color-heatmap-4)",
] as const;

const CELL_OUTLINE_STYLE = {
  outline: "1px solid var(--color-heatmap-border)",
  outlineOffset: "-1px",
} as const;

const MONTH_NAMES = [
  "Jan",
  "Feb",
  "Mar",
  "Apr",
  "May",
  "Jun",
  "Jul",
  "Aug",
  "Sep",
  "Oct",
  "Nov",
  "Dec",
] as const;

export function intensityLevel(count: number): 0 | 1 | 2 | 3 | 4 {
  if (count <= 0) return 0;
  if (count <= 2) return 1;
  if (count <= 5) return 2;
  if (count <= 9) return 3;
  return 4;
}

interface HeatmapCell {
  isoDate: string;
  count: number;
  level: 0 | 1 | 2 | 3 | 4;
  commits: number;
  prs: number;
  reviews: number;
  merges: number;
}

function buildWeeks(days: ContributionDayView[], toIso?: string): {
  weeks: HeatmapCell[][];
  monthLabels: Array<{ col: number; label: string }>;
} {
  const byDay = new Map<string, ContributionDayView>();
  for (const d of days) {
    byDay.set(d.day.slice(0, 10), d);
  }

  const endDate = toIso && !Number.isNaN(Date.parse(toIso))
    ? new Date(`${toIso.slice(0, 10)}T00:00:00Z`)
    : new Date();
  endDate.setUTCHours(0, 0, 0, 0);

  // Align to 52 full weeks ending on endDate's Saturday (or endDate itself)
  const totalDays = 52 * 7;
  const startDate = new Date(endDate);
  startDate.setUTCDate(startDate.getUTCDate() - (totalDays - 1));

  const weeks: HeatmapCell[][] = [];
  const monthLabels: Array<{ col: number; label: string }> = [];
  let lastMonth = -1;

  for (let w = 0; w < 52; w += 1) {
    const col: HeatmapCell[] = [];
    for (let d = 0; d < 7; d += 1) {
      const cur = new Date(startDate);
      cur.setUTCDate(startDate.getUTCDate() + w * 7 + d);
      const isoDate = cur.toISOString().slice(0, 10);
      const rec = byDay.get(isoDate);
      const count = rec?.total_count ?? 0;
      if (d === 0) {
        const m = cur.getUTCMonth();
        if (m !== lastMonth) {
          monthLabels.push({ col: w, label: MONTH_NAMES[m] ?? "" });
          lastMonth = m;
        }
      }
      col.push({
        isoDate,
        count,
        level: intensityLevel(count),
        commits: rec?.commit_count ?? 0,
        prs: rec?.pr_count ?? 0,
        reviews: rec?.review_count ?? 0,
        merges: rec?.merge_count ?? 0,
      });
    }
    weeks.push(col);
  }
  return { weeks, monthLabels };
}

export function ContributionHeatmap({
  totalContributions,
  days,
  to,
}: ContributionHeatmapProps) {
  const { weeks, monthLabels } = buildWeeks(days, to);

  return (
    <section
      aria-label="Contribution heatmap"
      className="rounded-lg border border-border-subtle bg-surface p-4"
    >
      <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-baseline gap-2">
          <h2 className="font-display text-sm font-semibold text-text-primary">
            {totalContributions.toLocaleString()} contributions in the last year
          </h2>
          <span className="text-xs text-text-muted">
            Commits, Pull Requests, Reviews &amp; Gate Merges
          </span>
        </div>

        <div className="flex items-center gap-1.5 text-[11px] text-text-muted">
          <span>Less</span>
          {RAMP_TOKENS.map((token, idx) => (
            <span
              key={token}
              aria-hidden="true"
              data-heatmap-legend={idx}
              className="inline-block h-2.5 w-2.5 rounded-[2px]"
              style={{ backgroundColor: token, ...CELL_OUTLINE_STYLE }}
            />
          ))}
          <span>More</span>
        </div>
      </div>

      <div className="overflow-x-auto pb-1">
        <div className="inline-flex min-w-max flex-col gap-1">
          <div className="ml-8 grid grid-cols-52 gap-[3px] text-[10px] text-text-muted">
            {weeks.map((_, colIdx) => {
              const found = monthLabels.find((m) => m.col === colIdx);
              return (
                <span key={colIdx} className="w-[11px] whitespace-nowrap">
                  {found ? found.label : ""}
                </span>
              );
            })}
          </div>

          <div className="flex items-start gap-2">
            <div className="grid w-6 grid-rows-7 gap-[3px] text-[10px] leading-[11px] text-text-muted">
              <span />
              <span>Mon</span>
              <span />
              <span>Wed</span>
              <span />
              <span>Fri</span>
              <span />
            </div>

            <div
              className="grid grid-flow-col grid-rows-7 gap-[3px]"
              role="grid"
              aria-label="52-week contribution activity grid"
            >
              {weeks.flatMap((week) =>
                week.map((cell) => (
                  <div
                    key={cell.isoDate}
                    role="gridcell"
                    data-date={cell.isoDate}
                    data-level={cell.level}
                    title={`${cell.isoDate}: ${cell.count} contribution${cell.count === 1 ? "" : "s"} (${cell.commits} commits, ${cell.prs} PRs, ${cell.reviews} reviews, ${cell.merges} merges)`}
                    className="h-[11px] w-[11px] rounded-[2px] transition-opacity hover:opacity-85"
                    style={{ backgroundColor: RAMP_TOKENS[cell.level], ...CELL_OUTLINE_STYLE }}
                  />
                )),
              )}
            </div>
          </div>
        </div>
      </div>
    </section>
  );
}
