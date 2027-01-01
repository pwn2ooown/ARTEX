"use client";

import * as React from "react";

import { useQuery, useQueryClient } from "@tanstack/react-query";
import { CheckIcon, UsersIcon } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { t } from "@/i18n";
import { api } from "@/lib/api";

// TaskWorkerControl shows and edits a task's concurrent worker count. A value set
// here overrides the global `workers` setting for this task only, and is applied
// to the running pool at once — workers finish their current intent before the
// pool resizes, so nothing in flight is interrupted. Clearing it (Use global)
// falls back to the global default.
export function TaskWorkerControl({ taskId }: { taskId: string }) {
  const qc = useQueryClient();
  const { data } = useQuery({
    queryKey: ["task-workers", taskId],
    queryFn: () => api.taskWorkers(taskId),
    staleTime: 10_000,
  });

  const [draft, setDraft] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  const [err, setErr] = React.useState("");

  // Keep the input in step with the fetched value while the user is idle.
  React.useEffect(() => {
    if (data && !busy) setDraft(String(data.workers));
  }, [data?.workers, busy, data]);

  if (!data) return null;

  const parsed = Number.parseInt(draft, 10);
  const valid = Number.isFinite(parsed) && parsed >= 1 && parsed <= data.max;
  const dirty = valid && parsed !== data.workers;

  const save = async (workers: number | null) => {
    setBusy(true);
    setErr("");
    try {
      const res = await api.setTaskWorkers(taskId, workers);
      qc.setQueryData(["task-workers", taskId], res);
      setDraft(String(res.workers));
    } catch (e) {
      setErr(e instanceof Error ? e.message : t("Failed to save"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card>
      <CardHeader className="pb-2">
        <CardTitle className="flex items-center gap-2 text-sm">
          <UsersIcon className="size-4" /> {t("Worker count")}
        </CardTitle>
      </CardHeader>
      <CardContent className="flex flex-wrap items-center gap-3">
        <Input
          type="number"
          min={1}
          max={data.max}
          value={draft}
          disabled={busy}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && dirty) void save(parsed);
          }}
          className="w-24 tabular-nums"
          aria-label={t("Worker count")}
        />
        <Button size="sm" disabled={!dirty || busy} onClick={() => void save(parsed)}>
          <CheckIcon className="size-3.5" /> {t("Apply")}
        </Button>
        {data.overridden && (
          <Button size="sm" variant="ghost" disabled={busy} onClick={() => void save(null)}>
            {t("Use global ({count})", { count: data.default })}
          </Button>
        )}
        <span className="text-muted-foreground text-xs">
          {data.overridden
            ? t("Per-task override · applied to running workers without interrupting them")
            : t("Using the global default · set a value to override for this task")}
        </span>
        {err && <span className="text-destructive text-xs">{err}</span>}
      </CardContent>
    </Card>
  );
}
