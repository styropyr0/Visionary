import { useEffect, useMemo, useRef, useState } from "react";
import { Braces, Pin, Search, Type, X } from "lucide-react";
import { formatCount } from "../lib/format";
import { usePopover } from "../components/Toolbar";
import { LEVELS, filterTerm, logsApi, quoteValue, type FieldCount, type LogFilter } from "../lib/applogs";

const FIELDS: [string, string][] = [
  ["level", "trace … fatal, or warn+ for that level and worse"],
  ["service", "The service that logged it"],
  ["source", "How it arrived: go, otlp, syslog, docker…"],
  ["host", "The machine"],
  ["container", "The container"],
  ["logger", "Logger or category name"],
  ["version", "The release"],
  ["instance", "The process"],
  ["message", "The message text"],
  ["request", "Lines of one request"],
  ["trace", "Lines of one trace"],
  ["user", "The signed-in user"],
  ["session", "The browser or app session"],
  ["file", "Source file that logged it"],
  ["line", "Source line"],
  ["func", "Function that logged it"],
  ["pattern", "Lines with the same message template"],
];

const COLUMN_FOR: Record<string, string> = {
  request: "request_id",
  trace: "trace_id",
  user: "user_id",
  session: "session_id",
  file: "code_file",
  line: "code_line",
  func: "code_func",
};

interface Suggestion {
  kind: "field" | "value";
  label: string;
  insert: string;
  hint?: string;
}

function tokenAt(text: string, caret: number): { start: number; token: string } {
  let start = 0;
  let quoted = false;
  for (let i = 0; i < caret; i++) {
    const c = text[i];
    if (c === '"') quoted = !quoted;
    else if (!quoted && (c === " " || c === "(" || c === ")")) start = i + 1;
  }
  return { start, token: text.slice(start, caret) };
}

/** A search box that suggests field names, then their values */
export function QueryInput({
  value,
  onChange,
  onSubmit,
  from,
  to,
  fields,
}: {
  value: string;
  onChange: (v: string) => void;
  onSubmit: (v: string) => void;
  from: Date;
  to: Date;
  fields?: FieldCount[];
}) {
  const input = useRef<HTMLInputElement>(null);
  const [caret, setCaret] = useState(0);
  const [focused, setFocused] = useState(false);
  const [closed, setClosed] = useState(false);
  const [active, setActive] = useState(-1);
  const [values, setValues] = useState<{ key: string; list: { value: unknown; count: number }[] } | null>(null);

  const { start, token } = tokenAt(value, caret);
  const neg = token.startsWith("-") ? "-" : "";
  const bare = token.slice(neg.length);
  const colon = bare.indexOf(":");
  const field = colon > 0 ? bare.slice(0, colon) : "";
  const typed = colon > 0 ? bare.slice(colon + 1).replace(/^"/, "") : "";
  const comparing = /^[<>]/.test(typed);
  const valueKey = field && !comparing ? `${field}\n${typed}\n${from.getTime()}\n${to.getTime()}` : "";

  useEffect(() => {
    if (!valueKey || !focused || field === "level") return;
    const ctl = new AbortController();
    const id = window.setTimeout(() => {
      logsApi
        .values(from, to, "", COLUMN_FOR[field.toLowerCase()] ?? field, typed, ctl.signal)
        .then((r) => setValues({ key: valueKey, list: r.values }))
        .catch(() => undefined);
    }, 150);
    return () => {
      window.clearTimeout(id);
      ctl.abort();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [valueKey, focused]);

  const suggestions = useMemo<Suggestion[]>(() => {
    if (field) {
      if (comparing) return [];
      if (field.toLowerCase() === "level") {
        const opts = [...LEVELS.map((l) => [l, ""] as const), ["warn+", "Warn and worse"] as const, ["error+", "Error and worse"] as const];
        return opts
          .filter(([l]) => l.startsWith(typed.toLowerCase()))
          .map(([l, hint]) => ({ kind: "value", label: l, insert: `${neg}level:${l} `, hint }));
      }
      if (!values || values.key !== valueKey) return [];
      return values.list.map((v) => ({ kind: "value", label: String(v.value), insert: `${neg}${field}:${quoteValue(v.value)} `, hint: formatCount(v.count) }));
    }
    if (!bare && value.trim()) return [];
    const t = bare.toLowerCase();
    const known = FIELDS.filter(([f]) => f.startsWith(t)).map(([f, hint]) => ({ kind: "field" as const, label: f, insert: `${neg}${f}:`, hint }));
    const own = (fields ?? [])
      .filter((f) => !f.column && f.name.toLowerCase().includes(t))
      .slice(0, 12)
      .map((f) => ({ kind: "field" as const, label: f.name, insert: `${neg}${f.name}:`, hint: `${formatCount(f.count)} lines` }));
    return [...known, ...own].slice(0, 14);
  }, [field, comparing, typed, neg, values, valueKey, bare, value, fields]);

  const open = focused && !closed && suggestions.length > 0;
  useEffect(() => setActive(-1), [token]);

  const accept = (s: Suggestion) => {
    const next = value.slice(0, start) + s.insert + value.slice(caret).replace(/^\S*/, "");
    const at = start + s.insert.length;
    onChange(next);
    setCaret(at);
    setClosed(false);
    requestAnimationFrame(() => {
      input.current?.focus();
      input.current?.setSelectionRange(at, at);
    });
  };

  const sync = () => setCaret(input.current?.selectionStart ?? value.length);

  return (
    <div className="search lg-q">
      <Search size={14} />
      <input
        ref={input}
        className="input mono"
        value={value}
        onChange={(e) => {
          onChange(e.target.value);
          setCaret(e.target.selectionStart ?? e.target.value.length);
          setClosed(false);
        }}
        onSelect={sync}
        onFocus={() => {
          setFocused(true);
          sync();
        }}
        onBlur={() => setFocused(false)}
        onKeyDown={(e) => {
          if (open && e.key === "ArrowDown") {
            e.preventDefault();
            setActive((a) => (a + 1) % suggestions.length);
          } else if (open && e.key === "ArrowUp") {
            e.preventDefault();
            setActive((a) => (a <= 0 ? suggestions.length - 1 : a - 1));
          } else if (open && active >= 0 && (e.key === "Enter" || e.key === "Tab")) {
            e.preventDefault();
            accept(suggestions[active]);
          } else if (open && e.key === "Tab") {
            e.preventDefault();
            accept(suggestions[0]);
          } else if (e.key === "Escape") {
            setClosed(true);
          } else if (e.key === "Enter") {
            setClosed(true);
            onSubmit(value);
          }
        }}
        placeholder="timeout level:error+ service:api -healthz order_id:42"
        aria-label="Search logs"
        aria-autocomplete="list"
        aria-expanded={open}
        aria-controls="lg-suggest"
        aria-activedescendant={open && active >= 0 ? `lg-suggest-${active}` : undefined}
        role="combobox"
        spellCheck={false}
        autoComplete="off"
      />
      {value && (
        <button type="button" className="icon-btn" aria-label="Clear the search" onClick={() => onSubmit("")}>
          <X size={14} />
        </button>
      )}
      {open && (
        <ul className="lg-suggest" id="lg-suggest" role="listbox" aria-label={field ? `Values of ${field}` : "Fields"}>
          {suggestions.map((s, i) => (
            <li
              key={`${s.kind}:${s.label}`}
              id={`lg-suggest-${i}`}
              role="option"
              aria-selected={i === active}
              className={i === active ? "on" : ""}
              onMouseDown={(e) => {
                e.preventDefault();
                accept(s);
              }}
              onMouseEnter={() => setActive(i)}
            >
              {s.kind === "field" ? <Braces size={13} aria-hidden /> : <Type size={13} aria-hidden />}
              <span className="mono lg-suggest-label">{s.label}</span>
              {s.hint && <span className="dim lg-suggest-hint">{s.hint}</span>}
            </li>
          ))}
          <li className="lg-suggest-foot dim" aria-hidden>
            ↑↓ to pick · Tab or Enter to insert · Esc to close
          </li>
        </ul>
      )}
    </div>
  );
}

/** The filter pills under the search bar */
export function FilterBar({ filters, onChange, onEdit }: { filters: LogFilter[]; onChange: (f: LogFilter[]) => void; onEdit: (term: string) => void }) {
  if (filters.length === 0) return null;
  const update = (i: number, patch: Partial<LogFilter> | null) =>
    onChange(patch === null ? filters.filter((_, j) => j !== i) : filters.map((f, j) => (j === i ? { ...f, ...patch } : f)));
  const loose = filters.filter((f) => !f.pinned).length;
  return (
    <div className="lg-pills" aria-label="Filters">
      {filters.map((f, i) => (
        <FilterPill
          key={`${f.field}:${f.value}`}
          filter={f}
          onChange={(patch) => update(i, patch)}
          onEdit={() => {
            update(i, null);
            onEdit(filterTerm(f));
          }}
        />
      ))}
      {filters.length > 1 && (
        <span className="lg-pills-end">
          <button type="button" className="btn sm" onClick={() => onChange(filters.map((f) => ({ ...f, disabled: !filters.some((x) => x.disabled) })))}>
            {filters.some((f) => f.disabled) ? "Turn all on" : "Turn all off"}
          </button>
          {loose > 0 && (
            <button type="button" className="btn sm" onClick={() => onChange(filters.filter((f) => f.pinned))}>
              Remove {loose === filters.length ? "all" : "unpinned"}
            </button>
          )}
        </span>
      )}
    </div>
  );
}

function FilterPill({ filter: f, onChange, onEdit }: { filter: LogFilter; onChange: (patch: Partial<LogFilter> | null) => void; onEdit: () => void }) {
  const { open, setOpen, ref } = usePopover();
  const label = `${f.negate ? "NOT " : ""}${f.field}: ${f.value}`;
  const act = (patch: Partial<LogFilter> | null) => {
    onChange(patch);
    setOpen(false);
  };
  return (
    <div className={`popover-anchor lg-pill ${f.negate ? "neg" : ""} ${f.disabled ? "off" : ""}`} ref={ref}>
      <button type="button" className="lg-pill-main" onClick={() => setOpen(!open)} aria-haspopup="menu" aria-expanded={open} title={f.disabled ? `${label} (off)` : label}>
        {f.pinned && <Pin size={11} aria-label="Pinned" />}
        <span className="mono">{label}</span>
      </button>
      <button type="button" className="lg-pill-x" aria-label={`Remove ${label}`} onClick={() => onChange(null)}>
        <X size={12} />
      </button>
      {open && (
        <div className="popover lg-pill-menu" role="menu">
          <button type="button" role="menuitem" className="menu-row" onClick={() => act({ negate: !f.negate })}>
            {f.negate ? "Include matching lines" : "Exclude matching lines"}
          </button>
          <button type="button" role="menuitem" className="menu-row" onClick={() => act({ disabled: !f.disabled })}>
            {f.disabled ? "Turn on" : "Turn off for now"}
          </button>
          <button type="button" role="menuitem" className="menu-row" onClick={() => act({ pinned: !f.pinned })}>
            {f.pinned ? "Unpin" : "Pin: keep it on every visit and tab"}
          </button>
          <button
            type="button"
            role="menuitem"
            className="menu-row"
            onClick={() => {
              setOpen(false);
              onEdit();
            }}
          >
            Edit as text in the search
          </button>
          <div className="menu-sep" />
          <button type="button" role="menuitem" className="menu-row" onClick={() => act(null)}>
            Remove
          </button>
        </div>
      )}
    </div>
  );
}
