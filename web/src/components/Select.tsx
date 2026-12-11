import { useEffect, useState, type ReactNode } from "react";
import { Check, ChevronDown, Search } from "lucide-react";
import { FloatingMenu } from "./Floating";
import { usePopover } from "./Toolbar";

export interface Option {
  value: string;
  label: string;
}

interface Props {
  value: string;
  options: Option[];
  onChange: (value: string) => void;
  /** Names the control for screen readers. */
  label: string;
  icon?: ReactNode;
  /** Caps the button width; long labels truncate. */
  maxWidth?: number;
  /** Which edge the menu lines up with: right in the toolbar, left in filter rows. */
  align?: "left" | "right";
  disabled?: boolean;
  searchable?: boolean;
}

/** A dropdown styled like the toolbar's other menus (the time range picker). */
export function Select({ value, options, onChange, label, icon, maxWidth, align = "right", disabled, searchable }: Props) {
  const { open, setOpen, ref, menuRef } = usePopover();
  const current = options.find((o) => o.value === value) ?? options[0];
  const canSearch = searchable ?? options.length > 12;
  const [find, setFind] = useState("");
  useEffect(() => {
    if (!open) setFind("");
  }, [open]);
  const needle = find.trim().toLowerCase();
  const shown = needle ? options.filter((o) => o.label.toLowerCase().includes(needle) || o.value.toLowerCase().includes(needle)) : options;
  return (
    <div className="popover-anchor" ref={ref}>
      <button type="button" className="btn" disabled={disabled} onClick={() => setOpen(!open)} aria-haspopup="menu" aria-expanded={open} aria-label={`${label}: ${current?.label ?? ""}`} style={{ maxWidth }}>
        {icon}
        <span className="btn-label">{current?.label}</span>
        <ChevronDown size={14} />
      </button>
      {open && (
        <FloatingMenu anchor={ref} menuRef={menuRef} align={align} className="menu-scroll" role="menu" style={{ minWidth: 200 }}>
          {canSearch && (
            <div className="menu-find">
              <Search size={13} aria-hidden />
              <input
                className="input"
                autoFocus
                value={find}
                placeholder="Filter"
                aria-label={`Filter ${label}`}
                onChange={(e) => setFind(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && shown[0]) {
                    onChange(shown[0].value);
                    setOpen(false);
                  }
                }}
              />
            </div>
          )}
          {canSearch && shown.length === 0 && <div className="menu-empty dim">Nothing matches</div>}
          {shown.map((o) => {
            const selected = o.value === value;
            return (
              <button type="button"
                key={o.value}
                role="menuitemradio"
                aria-checked={selected}
                className={`menu-row ${selected ? "selected" : ""}`}
                onClick={() => {
                  onChange(o.value);
                  setOpen(false);
                }}
              >
                <span className="check">{selected && <Check size={16} strokeWidth={3} />}</span>
                <span className="menu-label">{o.label}</span>
              </button>
            );
          })}
        </FloatingMenu>
      )}
    </div>
  );
}
