import React, { useState } from "react";
import { Chip, MenuItem, Paper, TextField } from "@mui/material";
import { useQuery } from "react-query";
import { useSearchParams } from "react-router-dom";
import moment from "moment/moment";
import { getJourney, JourneyLog } from "../api/transactions";

// What each tagged step means, in the order a visit normally goes.
const label = (l: JourneyLog): string => {
  const f = l.fields;
  switch (f.step) {
    case "sb_job":
      return `S&B sent ${f.deviceType} ${f.jobType} (job ${f.jobId}, device ${f.device})`;
    case "http":
      return httpLabel(l);
    case "entry_no_site":
      return `Facility ${f.facility} is on no vendor site, entry rejected`;
    case "entry_save_failed":
      return "Could not save the entry";
    case "verify_start":
      return "Verify vehicle → called";
    case "vendor_accepted":
      return f.sessionId ? `Accepted, session ${f.sessionId}` : "Accepted";
    case "vendor_rejected":
      return "Rejected";
    case "no_vendor_accepted":
      return "No vendor accepted the plate";
    case "vendor_won":
      return "Won the entry";
    case "cancel_entry":
      return `Cancel entry: ${f.reason}${f.result ? ` (${f.result})` : ""}`;
    case "leave_loop_wait":
      return `Waiting up to ${f.timeoutSec}s for ENTRY LEAVE_LOOP`;
    case "entry_cancelled_no_leave_loop":
      return `No ENTRY LEAVE_LOOP within ${f.timeoutSec}s, cancelling`;
    case "leave_loop_after_cancel":
      return "LEAVE_LOOP arrived after the entry was cancelled";
    case "exit_after_cancel":
      return "Exit for an entry that was cancelled";
    case "no_vendor_site":
      return `The vendor has no site for facility ${f.facility}`;
    case "visit_not_found":
      return "No visit found for this transaction";
    case "payment_done":
      return `Paid ${f.amount}`;
    case "payment_failed":
      return `Payment failed${f.amount !== undefined ? ` (${f.amount})` : ""}`;
    case "zero_amount_charge":
      return `Exit without payment (last step ${f.previousStep}), charging 0`;
    case "sb_not_configured":
      return `No S&B config for facility ${f.facility} device ${f.device}`;
    default:
      return f.step;
  }
};

// httpWhat names the call from its URL.
const httpWhat = (l: JourneyLog): string => {
  const f = l.fields;
  const path = (() => {
    try {
      return new URL(f.url).pathname;
    } catch {
      return f.url || "";
    }
  })();
  const what = path.endsWith("/finalmessage")
    ? (f["request-body"] || "").includes("<customerInformation>")
      ? "Final message: customer"
      : "Final message: empty (reject / ack)"
    : path.endsWith("/falcon/device/status") ||
        (f.method === "POST" && path.endsWith("/parking/sessions"))
      ? "Verify vehicle"
      : path.endsWith("/falcon/parking/transaction") || path.endsWith("/charge")
        ? "Charge"
        : path.endsWith("/close")
          ? "Close session"
          : path.includes("/cancel/transaction-order")
            ? "Void charge"
            : f.method === "PUT" && path.includes("/parking/sessions/")
              ? "Void session"
              : `${f.method} ${path}`;
  return what;
};

const httpLabel = (l: JourneyLog): string => {
  const f = l.fields;
  const result = f.error ? `failed: ${f.error}` : f.status;
  return `${httpWhat(l)} → ${result} (${f.durationMs ?? "?"} ms)`;
};

const isError = (l: JourneyLog) =>
  l.level === "error" ||
  !!l.fields.error ||
  (l.fields.step === "http" && !/^2/.test(l.fields.status || ""));

const color = (l: JourneyLog) =>
  isError(l)
    ? "text-red-700"
    : l.level === "warn"
      ? "text-amber-700"
      : "text-gray-900";

const pretty = (raw?: string) => {
  if (!raw) return "";
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
};

// micros is an ISO time in microseconds since the epoch. Date keeps only
// milliseconds, so the rest of the fraction is read from the string; Go trims
// trailing zeros, hence the padding.
const micros = (iso: string) => {
  const fraction = (iso.match(/\.(\d+)/)?.[1] || "").padEnd(6, "0");
  return moment(iso).valueOf() * 1000 + +fraction.slice(3, 6);
};

// clock is the local time of day to the microsecond.
const clock = (us: number) =>
  `${moment(Math.floor(us / 1000))
    .local()
    .format("HH:mm:ss.SSS")}${String(us % 1000).padStart(3, "0")}`;

// Row is one line of the timeline. An HTTP call gives two: sent at its
// startedAt, and the reply at createdAt. For verify, the verify_start step
// before them marks the call; the gap to sent is the vendor's preparation
// (TNG signs its request).
interface Row {
  key: string;
  at: string;
  log: JourneyLog;
  sent?: boolean;
}

const rows = (logs: JourneyLog[]): Row[] =>
  logs
    .flatMap((log): Row[] => {
      const reply = { key: log.id, at: log.createdAt, log };
      return log.fields.step === "http" && log.fields.startedAt
        ? [
            {
              key: `${log.id}-sent`,
              at: log.fields.startedAt,
              log,
              sent: true,
            },
            reply,
          ]
        : [reply];
    })
    .sort((a, b) => micros(a.at) - micros(b.at));

const Step = ({ row, start }: { row: Row; start: number }) => {
  const [open, setOpen] = useState(false);
  const { log, sent } = row;
  const f = log.fields;
  const { step, btid, lpn, party, ...rest } = f;
  const t = micros(row.at);
  return (
    <div className="border-b last:border-b-0">
      <button
        className="w-full flex gap-3 items-center py-2 px-3 text-left hover:bg-gray-50"
        onClick={() => setOpen(!open)}
      >
        <span className="w-32 shrink-0 font-mono text-xs text-gray-500">
          {clock(t)}
          <br />+{((t - start) / 1e6).toFixed(6)}s
        </span>
        <span className="w-28 shrink-0">
          {party && (
            <Chip
              size="small"
              label={party}
              color={party === "S&B" ? "default" : "primary"}
              variant="outlined"
            />
          )}
        </span>
        <span className={`flex-1 ${sent ? "text-gray-500" : color(log)}`}>
          {sent ? `${httpWhat(log)} → request sent` : label(log)}
          {f.error && f.step !== "http" && (
            <span className="block text-xs">{f.error}</span>
          )}
        </span>
        <span className="text-gray-400">{open ? "▾" : "▸"}</span>
      </button>
      {open && (
        <div className="px-3 pb-3 grid gap-2 text-xs">
          {step === "http" ? (
            <>
              <div className="font-mono text-gray-600">
                {f.method} {f.url}
              </div>
              <div>
                <div className="font-semibold">Request</div>
                <pre className="bg-gray-100 p-2 overflow-auto whitespace-pre-wrap break-all">
                  {pretty(f["request-body"])}
                </pre>
              </div>
              <div>
                <div className="font-semibold">Response</div>
                <pre className="bg-gray-100 p-2 overflow-auto whitespace-pre-wrap break-all">
                  {pretty(f["response-body"]) || f.error}
                </pre>
              </div>
            </>
          ) : (
            <pre className="bg-gray-100 p-2 overflow-auto whitespace-pre-wrap break-all">
              {JSON.stringify(rest, null, 2)}
            </pre>
          )}
        </div>
      )}
    </div>
  );
};

// summary is a one-line outcome for the visit header.
const summary = (logs: JourneyLog[]) => {
  const has = (step: string) => logs.find((l) => l.fields.step === step);
  const job = (deviceType: string, jobType: string) =>
    logs.find(
      (l) =>
        l.fields.step === "sb_job" &&
        l.fields.deviceType === deviceType &&
        l.fields.jobType === jobType,
    );
  const won = has("vendor_won");
  const parts: string[] = [];
  if (has("entry_no_site")) parts.push("Facility not configured");
  if (has("no_vendor_accepted")) parts.push("No vendor accepted");
  if (won) parts.push(`Won by ${won.fields.party}`);
  if (has("entry_cancelled_no_leave_loop"))
    parts.push("Cancelled, no entry leave loop");
  else if (job("ENTRY", "LEAVE_LOOP")) parts.push("Entered");
  const paid = has("payment_done");
  if (paid) parts.push(`Paid ${paid.fields.amount}`);
  if (has("payment_failed")) parts.push("Payment failed");
  if (job("EXIT", "LEAVE_LOOP")) parts.push("Exited");
  return parts.join(" · ") || "In progress";
};

const DAYS = [1, 7, 30, 90];

const JourneyPage = () => {
  const [params, setParams] = useSearchParams();
  const lpn = params.get("lpn") || "";
  const days = +(params.get("days") || "7");
  const [input, setInput] = useState(lpn);

  const { data, isFetching, error } = useQuery(
    ["journey", lpn, days],
    () =>
      getJourney({
        lpn,
        startAt: moment().subtract(days, "days").utc().toDate(),
      }),
    { enabled: !!lpn, refetchInterval: 5000 },
  );

  // Visits newest first, steps oldest first within a visit.
  const visits = new Map<string, JourneyLog[]>();
  [...(data || [])].reverse().forEach((l) => {
    const key = l.fields.btid || `unidentified-${l.id}`;
    visits.set(key, [...(visits.get(key) || []), l]);
  });
  const ordered = Array.from(visits.entries()).reverse();

  const search = (e: React.FormEvent) => {
    e.preventDefault();
    setParams({ lpn: input.trim(), days: `${days}` });
  };

  return (
    <div className="p-4 px-8">
      <form className="flex gap-2 items-center py-4" onSubmit={search}>
        <TextField
          size="small"
          label="License plate"
          value={input}
          onChange={(e) => setInput(e.target.value)}
          autoFocus
        />
        <TextField
          select
          size="small"
          label="Within"
          className="w-32"
          value={days}
          onChange={(e) =>
            setParams({ lpn, days: e.target.value as unknown as string })
          }
        >
          {DAYS.map((d) => (
            <MenuItem key={d} value={d}>
              {d === 1 ? "1 day" : `${d} days`}
            </MenuItem>
          ))}
        </TextField>
        <button
          type="submit"
          className="px-4 py-2 bg-gray-800 text-white rounded"
        >
          Show journey
        </button>
        {isFetching && <span className="text-gray-400 text-sm">loading…</span>}
      </form>

      {!!error && (
        <div className="text-red-700">Could not load the journey.</div>
      )}
      {lpn && data && ordered.length === 0 && (
        <div className="text-gray-500">
          No journey steps for {lpn} in the last {days} days. Visits from before
          journey logging was deployed do not appear here; use Logs for those.
        </div>
      )}

      <div className="grid gap-4">
        {ordered.map(([key, logs]) => {
          const timeline = rows(logs);
          const start = micros(timeline[0].at);
          const btid = logs[0].fields.btid;
          return (
            <Paper key={key}>
              <div className="px-3 py-2 border-b bg-gray-50 flex flex-wrap gap-x-4 items-baseline">
                <span className="font-semibold">
                  {moment(logs[0].createdAt)
                    .local()
                    .format("DD/MM/YYYY HH:mm:ss")}
                </span>
                <span>{summary(logs)}</span>
                <span className="font-mono text-xs text-gray-500 ml-auto">
                  {btid || "no transaction opened"}
                </span>
              </div>
              {timeline.map((r) => (
                <Step key={r.key} row={r} start={start} />
              ))}
            </Paper>
          );
        })}
      </div>
    </div>
  );
};

export default JourneyPage;
