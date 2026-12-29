import { useEffect, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { Check, Copy, X } from "lucide-react";
import type { Result } from "../lib/api";
import { formatCount } from "../lib/format";
import { copyText } from "../lib/clipboard";

function useEscape(onClose: () => void) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && onClose();
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);
}

interface ModalProps {
  title: string;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  narrow?: boolean;
  wide?: boolean;
}

// A modal can open over a drawer: Escape closes only the modal
function useModalEscape(onClose: () => void) {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.stopPropagation();
      onClose();
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [onClose]);
}

export function Modal({ title, onClose, children, footer, narrow, wide }: ModalProps) {
  useModalEscape(onClose);
  return createPortal(
    <>
      <div className="scrim" onClick={onClose} />
      <div className={`modal ${narrow ? "narrow" : ""} ${wide ? "wide" : ""}`} role="dialog" aria-modal="true" aria-label={title}>
        <div className="modal-head">
          <h2>{title}</h2>
          <button type="button" className="icon-btn" style={{ marginLeft: "auto" }} onClick={onClose} aria-label="Close">
            <X size={16} />
          </button>
        </div>
        <div className="modal-body">{children}</div>
        {footer && <div className="modal-foot">{footer}</div>}
      </div>
    </>,
    document.body,
  );
}

export function Drawer({ title, onClose, children, actions, className = "" }: { title: ReactNode; onClose: () => void; children: ReactNode; actions?: ReactNode; className?: string }) {
  useEscape(onClose);
  return createPortal(
    <>
      <div className="scrim" onClick={onClose} />
      <aside className={`drawer ${className}`} role="dialog" aria-modal="true">
        <div className="drawer-head">
          <h2>{title}</h2>
          <div style={{ marginLeft: "auto", display: "flex", gap: 4 }}>
            {actions}
            <button type="button" className="icon-btn" onClick={onClose} aria-label="Close">
              <X size={16} />
            </button>
          </div>
        </div>
        <div className="drawer-body">{children}</div>
      </aside>
    </>,
    document.body,
  );
}

export function CopyButton({ text, label = "Copy" }: { text: string; label?: string }) {
  const [state, setState] = useState<"" | "done" | "failed">("");
  return (
    <button type="button"
      className="btn ghost sm"
      title={state === "failed" ? "The browser refused. Select the text and copy it by hand." : undefined}
      onClick={async () => {
        setState((await copyText(text)) ? "done" : "failed");
        window.setTimeout(() => setState(""), 1800);
      }}
    >
      {state === "done" ? <Check size={14} /> : <Copy size={14} />}
      {state === "done" ? "Copied" : state === "failed" ? "Not copied" : label}
    </button>
  );
}

export function InspectModal({ title, result, onClose }: { title: string; result: Result; onClose: () => void }) {
  return (
    <Modal title={`Query · ${title}`} onClose={onClose}>
      <div className="meta-line" style={{ border: 0, padding: 0 }}>
        <span>{formatCount(result.rows.length, false)} rows returned{result.truncated ? " (truncated)" : ""}</span>
        <span>{formatCount(result.rows_read, false)} rows read</span>
        <span>{result.duration_ms.toFixed(1)} ms in D1</span>
        {result.bucket > 0 && <span>bucket {result.bucket}s</span>}
      </div>
      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
        <span className="section-label">SQL</span>
        <CopyButton text={result.sql} />
      </div>
      <pre className="code mono">{result.sql.trim()}</pre>
    </Modal>
  );
}
