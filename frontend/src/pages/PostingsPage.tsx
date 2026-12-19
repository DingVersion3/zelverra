import { useCallback, useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import {
  ArrowDown,
  ArrowUp,
  BookmarkPlus,
  ChevronLeft,
  ChevronRight,
  ChevronsUpDown,
  FileText,
  Filter,
  Plus,
  Search,
  X,
} from "lucide-react";
import { toast } from "sonner";
import { Events } from "@wailsio/runtime";

import {
  PostingService,
  SettingsService,
  SourceService,
  CompanyTier,
  PostingSort,
  PostingStatus,
  WorkMode,
  type PostingSummary,
} from "../../bindings/github.com/DingVersion3/zelverra/internal/services";
import { PostingsNew } from "../../bindings/events";
import {
  DEFAULT_PAGE_SIZE,
  POSTINGS_PAGE_SIZES,
  POSTING_STATUSES,
  TIERS,
  WORK_MODES,
  isPageSize,
  listStateFromParams,
  locationLine,
  paramsFromListState,
  statusLabel,
  tierLabel,
  toQuery,
  workModeLabel,
  type ListState,
} from "@/lib/postings";
import { cleanError } from "@/lib/errors";
import { relativeTime } from "@/lib/sources";
import { AddPostingLinkDialog } from "@/pages/postings/AddPostingLinkDialog";
import { EmptyState } from "@/components/EmptyState";
import { ErrorState } from "@/components/ErrorState";
import { PageHeader } from "@/components/PageHeader";
import { EvergreenLabel } from "@/components/GhostEvergreenLabels";
import { StatusChip } from "@/components/StatusChip";
import { HiddenByRulesLine } from "@/components/postings/HiddenByRulesLine";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";

type LoadState =
  | { status: "loading" }
  | { status: "error" }
  | { status: "ready" };

// Table gutters tighten below the xl breakpoint so every column, the full
// relative date included, fits beside the sidebar at 1024 px.
const CELL_X = "px-2 xl:px-3";

const sortButtonClass =
  "inline-flex items-center gap-1 rounded-md font-medium text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background";

function ariaSortFor(
  state: ListState,
  key: PostingSort,
): "ascending" | "descending" | undefined {
  if (state.sort !== key) return undefined;
  return state.descending ? "descending" : "ascending";
}

function SortHeaderButton({
  label,
  sortKey,
  state,
  onSort,
}: {
  label: string;
  sortKey: PostingSort;
  state: ListState;
  onSort: (key: PostingSort) => void;
}) {
  const active = state.sort === sortKey;
  const Arrow = state.descending ? ArrowDown : ArrowUp;
  return (
    <button type="button" onClick={() => onSort(sortKey)} className={sortButtonClass}>
      {label}
      {active ? <Arrow className="size-3.5" aria-hidden="true" /> : null}
    </button>
  );
}

function DateSortHeader({
  state,
  onSort,
}: {
  state: ListState;
  onSort: (key: PostingSort) => void;
}) {
  const dateSort =
    state.sort === PostingSort.SortByPosted
      ? PostingSort.SortByPosted
      : PostingSort.SortByFound;
  const active =
    state.sort === PostingSort.SortByFound || state.sort === PostingSort.SortByPosted;
  const Arrow = state.descending ? ArrowDown : ArrowUp;
  return (
    <div className="flex items-center gap-0.5">
      <button type="button" onClick={() => onSort(dateSort)} className={sortButtonClass}>
        {dateSort === PostingSort.SortByPosted ? "Posted" : "Found"}
        {active ? <Arrow className="size-3.5" aria-hidden="true" /> : null}
      </button>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <button
            type="button"
            aria-label="Choose which date to sort by"
            className="rounded-md p-1 text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
          >
            <ChevronsUpDown className="size-3.5" aria-hidden="true" />
          </button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start">
          <DropdownMenuLabel>Sort by date</DropdownMenuLabel>
          <DropdownMenuRadioGroup
            value={dateSort}
            onValueChange={(value) => onSort(value as PostingSort)}
          >
            <DropdownMenuRadioItem value={PostingSort.SortByFound}>
              Found
            </DropdownMenuRadioItem>
            <DropdownMenuRadioItem value={PostingSort.SortByPosted}>
              Posted
            </DropdownMenuRadioItem>
          </DropdownMenuRadioGroup>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );
}

function FilterMenu<T extends string>({
  label,
  options,
  selected,
  onChange,
}: {
  label: string;
  options: { value: T; label: string }[];
  selected: T[];
  onChange: (next: T[]) => void;
}) {
  const count = selected.length;
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button variant="outline" size="sm">
          <Filter className="size-4" aria-hidden="true" />
          {label}
          {count > 0 ? (
            <span className="rounded-sm bg-primary/10 px-1.5 py-0.5 text-xs font-semibold text-primary">
              {count}
            </span>
          ) : null}
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="max-h-72 overflow-y-auto">
        {options.map((option) => (
          <DropdownMenuCheckboxItem
            key={option.value}
            checked={selected.includes(option.value)}
            onCheckedChange={(checked) =>
              onChange(
                checked
                  ? [...selected, option.value]
                  : selected.filter((value) => value !== option.value),
              )
            }
          >
            {option.label}
          </DropdownMenuCheckboxItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function PostingsTableSkeleton() {
  return (
    <div
      aria-busy="true"
      aria-label="Loading postings"
      className="rounded-lg border border-border"
    >
      <div className="flex items-center gap-4 border-b border-border px-3 py-2.5">
        {[30, 15, 15, 10, 15, 15].map((width, index) => (
          <div
            key={index}
            className="h-4 animate-pulse rounded-md bg-muted"
            style={{ width: `${width}%` }}
          />
        ))}
      </div>
      {Array.from({ length: 8 }).map((_, index) => (
        <div
          key={index}
          className="flex items-center gap-4 border-b border-border px-3 py-3 last:border-0"
        >
          <div className="h-4 w-1/3 animate-pulse rounded-md bg-muted" />
          <div className="h-4 w-1/6 animate-pulse rounded-md bg-muted" />
          <div className="h-4 w-1/6 animate-pulse rounded-md bg-muted" />
          <div className="h-4 w-1/12 animate-pulse rounded-md bg-muted" />
          <div className="h-4 w-1/6 animate-pulse rounded-md bg-muted" />
          <div className="h-6 w-20 animate-pulse rounded-md bg-muted" />
        </div>
      ))}
    </div>
  );
}

export function PostingsPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const navigate = useNavigate();
  const state = useMemo(() => listStateFromParams(searchParams), [searchParams]);

  const [searchInput, setSearchInput] = useState(state.search);
  const [addOpen, setAddOpen] = useState(false);
  const [hasSources, setHasSources] = useState(true);
  const [pageSize, setPageSize] = useState<number>(DEFAULT_PAGE_SIZE);
  const [pageSizeLoaded, setPageSizeLoaded] = useState(false);
  const [loadState, setLoadState] = useState<LoadState>({ status: "loading" });
  const [result, setResult] = useState<{
    postings: PostingSummary[];
    total: number;
    filteredOut: number;
  }>({ postings: [], total: 0, filteredOut: 0 });

  const query = useMemo(() => toQuery(state, pageSize), [state, pageSize]);

  const queryString = searchParams.toString();
  const listUrl = queryString ? `/postings?${queryString}` : "/postings";

  // All list-state changes replace the current history entry so sorting,
  // filtering and searching do not pile up Back entries. The detail screen's
  // Back link already restores state via location.state.
  const applyState = useCallback(
    (patch: Partial<ListState> | ((current: ListState) => ListState)) => {
      setSearchParams(
        (prev) => {
          const current = listStateFromParams(prev);
          const next =
            typeof patch === "function"
              ? patch(current)
              : { ...current, ...patch };
          return paramsFromListState(next);
        },
        { replace: true },
      );
    },
    [setSearchParams],
  );

  // A silent reload keeps the current rows on screen; a normal one shows the
  // skeleton. The background Refresh action reloads silently.
  const load = useCallback(
    async (opts?: { silent?: boolean }) => {
      const silent = opts?.silent ?? false;
      if (!silent) setLoadState({ status: "loading" });
      try {
        const page = await PostingService.ListPostings(query);
        setResult({
          postings: page.postings ?? [],
          total: page.total,
          filteredOut: page.filteredOut,
        });
        setLoadState({ status: "ready" });
      } catch {
        if (silent) {
          toast.error("Couldn't refresh postings.");
        } else {
          setLoadState({ status: "error" });
        }
      }
    },
    [query],
  );

  useEffect(() => {
    if (!pageSizeLoaded) return;
    void load();
  }, [load, pageSizeLoaded]);

  // Read the saved page size once; until it loads the list stays on the
  // default so the first paint isn't empty.
  useEffect(() => {
    let cancelled = false;
    SettingsService.GetPostingsPageSize()
      .then((saved) => {
        if (!cancelled) setPageSize(isPageSize(saved) ? saved : DEFAULT_PAGE_SIZE);
      })
      .catch(() => {
        // Keep the default; a failure to read the setting isn't fatal.
        if (!cancelled) toast.error("Couldn't load your saved page size.");
      })
      .finally(() => {
        if (!cancelled) setPageSizeLoaded(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // Learn whether any source exists, to pick the right empty state.
  useEffect(() => {
    let cancelled = false;
    SourceService.ListSources()
      .then((sources) => {
        if (!cancelled) setHasSources((sources ?? []).length > 0);
      })
      .catch(() => {
        if (!cancelled) setHasSources(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // Keep the search box in sync with the URL (clear filters, back/forward).
  useEffect(() => {
    setSearchInput(state.search);
  }, [state.search]);

  // Push a settled search into the URL, debounced. The timeout is keyed on
  // the immediate input so Clear filters cancels any pending push instead of
  // resurrecting the old query.
  useEffect(() => {
    if (searchInput === state.search) return;
    const id = window.setTimeout(() => {
      applyState((current) =>
        current.search === searchInput
          ? current
          : { ...current, search: searchInput, page: 1 },
      );
    }, 300);
    return () => window.clearTimeout(id);
  }, [searchInput, state.search, applyState]);

  // New postings found in the background: a quiet toast with a Refresh action.
  // The list never reloads or reorders on its own.
  useEffect(() => {
    const off = Events.On(PostingsNew, (event) => {
      const count = event.data.count;
      toast(`${count} new ${count === 1 ? "posting" : "postings"}`, {
        description: "Refresh to see them.",
        action: { label: "Refresh", onClick: () => void load({ silent: true }) },
      });
    });
    return () => off();
  }, [load]);

  const handleSort = (key: PostingSort) => {
    applyState((current) => {
      if (current.sort === key) return { ...current, descending: !current.descending };
      const descending =
        key === PostingSort.SortByFound || key === PostingSort.SortByPosted;
      return { ...current, sort: key, descending };
    });
  };

  const setStatuses = (statuses: PostingStatus[]) =>
    applyState({ statuses, page: 1 });
  const setWorkModes = (workModes: WorkMode[]) =>
    applyState({ workModes, page: 1 });
  const setTiers = (tiers: CompanyTier[]) => applyState({ tiers, page: 1 });
  const showFilteredOut = () =>
    applyState((current) =>
      current.statuses.includes(PostingStatus.StatusFilteredOut)
        ? current
        : {
            ...current,
            statuses: [...current.statuses, PostingStatus.StatusFilteredOut],
            page: 1,
          },
    );
  const setIncludeClosed = (includeClosed: boolean) =>
    applyState({ includeClosed, page: 1 });
  const setPage = (page: number) => applyState({ page });

  const handlePageSizeChange = (size: number) => {
    setPageSize(size);
    applyState({ page: 1 });
    SettingsService.SetPostingsPageSize(size).catch(() => {
      toast.error("Couldn't save the page size.");
    });
  };

  const clearFilters = () => {
    setSearchInput("");
    applyState((current) => ({
      ...current,
      statuses: [],
      workModes: [],
      tiers: [],
      search: "",
      includeClosed: false,
      page: 1,
    }));
  };

  const openPosting = (id: number) => {
    navigate(`/postings/${id}`, { state: { from: listUrl } });
  };

  const handleShortlist = async (event: React.MouseEvent, id: number) => {
    event.stopPropagation();
    try {
      const updated = await PostingService.Shortlist(id);
      setResult((prev) => ({
        ...prev,
        postings: prev.postings.map((posting) =>
          posting.id === id ? updated : posting,
        ),
      }));
    } catch (err) {
      toast.error(cleanError(err));
    }
  };

  const handleAdded = () => {
    void load({ silent: true });
    toast.success("Posting added.");
  };

  const statusOptions = POSTING_STATUSES.map((status) => ({
    value: status,
    label: statusLabel(status),
  }));
  const modeOptions = WORK_MODES.map((mode) => ({
    value: mode,
    label: workModeLabel(mode),
  }));
  // Blocked companies only appear among filtered-out postings, so the Blocked
  // option is offered only once those are shown (or while it is selected).
  const showingFilteredOut = state.statuses.includes(PostingStatus.StatusFilteredOut);
  const tierOptions = TIERS.filter(
    (tier) =>
      tier !== CompanyTier.TierBlocked ||
      showingFilteredOut ||
      state.tiers.includes(tier),
  ).map((tier) => ({ value: tier, label: tierLabel(tier) }));

  const totalPages = Math.max(1, Math.ceil(result.total / pageSize));
  const firstRow = result.total === 0 ? 0 : (state.page - 1) * pageSize + 1;
  const lastRow = Math.min(state.page * pageSize, result.total);

  const hasActiveFilters =
    state.statuses.length > 0 ||
    state.workModes.length > 0 ||
    state.tiers.length > 0 ||
    state.search !== "";

  // The rules' hidden count comes from the backend; offer to show the hidden
  // postings unless the status filter already includes them.
  const showHiddenLine =
    loadState.status === "ready" &&
    result.filteredOut > 0 &&
    !showingFilteredOut;

  return (
    <div className="p-6 md:p-8">
      <div className="mb-6 flex flex-col gap-4 sm:flex-row sm:items-start sm:justify-between">
        <PageHeader
          title="Postings"
          description="Jobs that match your rules."
          className="mb-0"
        />
        <Button onClick={() => setAddOpen(true)}>
          <Plus aria-hidden="true" />
          Add link
        </Button>
      </div>

      <div className="mb-4 flex flex-wrap items-center gap-2">
        <div className="relative min-w-56 flex-1">
          <Search
            className="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground"
            aria-hidden="true"
          />
          <Input
            value={searchInput}
            onChange={(event) => setSearchInput(event.target.value)}
            placeholder="Search title or company"
            aria-label="Search postings"
            className="pl-9 pr-9"
          />
          {searchInput ? (
            <button
              type="button"
              onClick={() => setSearchInput("")}
              aria-label="Clear search"
              className="absolute right-2 top-1/2 -translate-y-1/2 rounded-sm p-1 text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
            >
              <X className="size-4" aria-hidden="true" />
            </button>
          ) : null}
        </div>

        <FilterMenu
          label="Status"
          options={statusOptions}
          selected={state.statuses}
          onChange={setStatuses}
        />
        <FilterMenu
          label="Work mode"
          options={modeOptions}
          selected={state.workModes}
          onChange={setWorkModes}
        />
        <FilterMenu
          label="Tier"
          options={tierOptions}
          selected={state.tiers}
          onChange={setTiers}
        />

        <div className="flex items-center gap-2 rounded-md border border-input bg-background px-3 py-1.5 text-sm shadow-sm">
          <Switch
            checked={state.includeClosed}
            onCheckedChange={setIncludeClosed}
            aria-label="Show closed postings"
          />
          <span>Show closed</span>
        </div>
      </div>

      {showHiddenLine ? (
        <HiddenByRulesLine count={result.filteredOut} onShow={showFilteredOut} />
      ) : null}

      {loadState.status === "loading" ? (
        <PostingsTableSkeleton />
      ) : loadState.status === "error" ? (
        <ErrorState
          title="Couldn't load postings"
          message="Something went wrong reading postings. Try again."
          onRetry={() => void load()}
        />
      ) : result.postings.length === 0 ? (
        !hasSources ? (
          <EmptyState
            icon={FileText}
            title="No postings yet. Add a source to start finding jobs."
            action={
              <Button onClick={() => navigate("/settings/sources")}>
                Go to Sources
              </Button>
            }
          />
        ) : hasActiveFilters ? (
          <EmptyState
            icon={FileText}
            title="No postings match these filters."
            action={
              <Button variant="outline" onClick={clearFilters}>
                Clear filters
              </Button>
            }
          />
        ) : result.filteredOut > 0 ? (
          <EmptyState
            icon={FileText}
            title="Your rules hide every posting so far."
            action={
              <Button variant="outline" onClick={() => navigate("/settings/rules")}>
                Edit rules
              </Button>
            }
          />
        ) : (
          <EmptyState
            icon={FileText}
            title="No postings yet."
            action={
              <Button onClick={() => setAddOpen(true)}>
                <Plus aria-hidden="true" />
                Add link
              </Button>
            }
          />
        )
      ) : (
        <div className="rounded-lg border border-border">
          <Table className="table-fixed">
            <TableHeader>
              <TableRow className="hover:bg-transparent">
                <TableHead
                  className={`${CELL_X} w-[20%] xl:w-[23%]`}
                  aria-sort={ariaSortFor(state, PostingSort.SortByTitle)}
                >
                  <SortHeaderButton
                    label="Title"
                    sortKey={PostingSort.SortByTitle}
                    state={state}
                    onSort={handleSort}
                  />
                </TableHead>
                <TableHead
                  className={`${CELL_X} w-[13%] xl:w-[12%]`}
                  aria-sort={ariaSortFor(state, PostingSort.SortByCompany)}
                >
                  <SortHeaderButton
                    label="Company"
                    sortKey={PostingSort.SortByCompany}
                    state={state}
                    onSort={handleSort}
                  />
                </TableHead>
                <TableHead className={`${CELL_X} w-[13%] whitespace-normal xl:w-[12%]`}>
                  Location &amp; mode
                </TableHead>
                <TableHead className={`${CELL_X} w-[11%] xl:w-[9%]`}>Tier</TableHead>
                <TableHead className={`${CELL_X} hidden xl:table-cell xl:w-[8%]`}>
                  Salary
                </TableHead>
                <TableHead
                  className={`${CELL_X} w-[18%] xl:w-[14%]`}
                  aria-sort={
                    state.sort === PostingSort.SortByFound ||
                    state.sort === PostingSort.SortByPosted
                      ? state.descending
                        ? "descending"
                        : "ascending"
                      : undefined
                  }
                >
                  <DateSortHeader state={state} onSort={handleSort} />
                </TableHead>
                <TableHead
                  className={`${CELL_X} w-[25%] xl:w-[22%]`}
                  aria-sort={ariaSortFor(state, PostingSort.SortByStatus)}
                >
                  <SortHeaderButton
                    label="Status"
                    sortKey={PostingSort.SortByStatus}
                    state={state}
                    onSort={handleSort}
                  />
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {result.postings.map((posting) => (
                <TableRow
                  key={posting.id}
                  onClick={() => openPosting(posting.id)}
                  className="cursor-pointer"
                >
                  <TableCell className={`${CELL_X} whitespace-normal`}>
                    <Link
                      to={`/postings/${posting.id}`}
                      state={{ from: listUrl }}
                      onClick={(event) => event.stopPropagation()}
                      className="break-words rounded-sm font-medium text-foreground hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background"
                    >
                      {posting.title}
                    </Link>
                    {posting.status === PostingStatus.StatusFilteredOut &&
                    posting.filterReason ? (
                      <p className="mt-0.5 break-words text-xs text-muted-foreground">
                        {posting.filterReason}
                      </p>
                    ) : null}
                  </TableCell>
                  <TableCell className={`${CELL_X} whitespace-normal break-words text-foreground`}>
                    {posting.company}
                  </TableCell>
                  <TableCell className={`${CELL_X} whitespace-normal text-muted-foreground`}>
                    <span
                      className="line-clamp-2 break-words"
                      title={locationLine(posting.locations, posting.workModes)}
                    >
                      {locationLine(posting.locations, posting.workModes)}
                    </span>
                  </TableCell>
                  <TableCell className={`${CELL_X} whitespace-normal break-words text-muted-foreground`}>
                    {posting.tier ? tierLabel(posting.tier) : "—"}
                  </TableCell>
                  <TableCell className={`${CELL_X} hidden xl:table-cell truncate text-muted-foreground tabular-nums`}>
                    {posting.salary || "—"}
                  </TableCell>
                  <TableCell className={`${CELL_X} whitespace-nowrap text-muted-foreground tabular-nums`}>
                    {relativeTime(
                      state.sort === PostingSort.SortByPosted
                        ? posting.postedAt
                        : posting.foundAt,
                    ) ?? "—"}
                  </TableCell>
                  <TableCell className={CELL_X}>
                    <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                      <StatusChip status={posting.status} />
                      {posting.evergreen ? <EvergreenLabel /> : null}
                      {posting.canShortlist ? (
                        <Button
                          variant="ghost"
                          size="sm"
                          onClick={(event) => void handleShortlist(event, posting.id)}
                          className="text-muted-foreground hover:text-foreground"
                        >
                          <BookmarkPlus aria-hidden="true" />
                          Shortlist
                        </Button>
                      ) : null}
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>

          <div className="flex flex-wrap items-center justify-between gap-2 border-t border-border px-3 py-2.5">
            <p className="text-sm text-muted-foreground tabular-nums">
              {firstRow}–{lastRow} of {result.total}
            </p>
            <div className="flex items-center gap-2">
              <label
                htmlFor="postings-page-size"
                className="text-sm text-muted-foreground"
              >
                Rows per page
              </label>
              <Select
                value={String(pageSize)}
                onValueChange={(value) => handlePageSizeChange(Number(value))}
              >
                <SelectTrigger
                  id="postings-page-size"
                  className="h-8 w-16"
                  aria-label="Rows per page"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {POSTINGS_PAGE_SIZES.map((size) => (
                    <SelectItem key={size} value={String(size)}>
                      {size}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Button
                variant="outline"
                size="sm"
                disabled={state.page <= 1}
                onClick={() => setPage(state.page - 1)}
              >
                <ChevronLeft aria-hidden="true" />
                Prev
              </Button>
              <Button
                variant="outline"
                size="sm"
                disabled={state.page >= totalPages}
                onClick={() => setPage(state.page + 1)}
              >
                Next
                <ChevronRight aria-hidden="true" />
              </Button>
            </div>
          </div>
        </div>
      )}

      <AddPostingLinkDialog
        open={addOpen}
        onOpenChange={setAddOpen}
        onAdded={handleAdded}
      />
    </div>
  );
}
