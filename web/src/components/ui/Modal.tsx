import { X } from "lucide-react";
import { useId, type ReactNode } from "react";
import { cn } from "@/lib/cn";
import { useDialog } from "@/lib/useDialog";
import { m } from "@/paraglide/messages";

type Props = {
  open: boolean;
  onClose: () => void;
  title?: ReactNode;
  description?: ReactNode;
  children: ReactNode;
  className?: string;
};

export function Modal({ open, onClose, title, description, children, className }: Props) {
  const ref = useDialog<HTMLDivElement>(open, onClose);
  const titleId = useId();

  if (!open) return null;
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4">
      <div
        className="absolute inset-0 bg-black/50 backdrop-blur-sm"
        aria-hidden="true"
        onClick={onClose}
      />
      <div
        ref={ref}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-labelledby={title ? titleId : undefined}
        className={cn(
          "outline-none relative z-10 w-full max-w-lg rounded-lg border border-border bg-card text-card-foreground shadow-xl p-6",
          className,
        )}
      >
        {title && <h2 id={titleId} className="text-lg font-semibold mb-1">{title}</h2>}
        {description && <p className="text-sm text-muted-foreground mb-4">{description}</p>}
        {children}
      </div>
    </div>
  );
}

type DrawerProps = {
  open: boolean;
  onClose: () => void;
  title?: ReactNode;
  children: ReactNode;
  className?: string;
};

export function Drawer({ open, onClose, title, children, className }: DrawerProps) {
  const ref = useDialog<HTMLDivElement>(open, onClose);
  const titleId = useId();
  if (!open) return null;
  return (
    <div className="fixed inset-0 z-40">
      <div className="absolute inset-0 bg-black/40" onClick={onClose} aria-hidden="true" />
      <div
        ref={ref}
        tabIndex={-1}
        role="dialog"
        aria-modal="true"
        aria-labelledby={title ? titleId : undefined}
        className={cn(
          "outline-none absolute right-0 top-0 h-full w-full max-w-xl bg-card border-l border-border shadow-xl overflow-y-auto",
          className,
        )}
      >
        <div className="px-4 sm:px-6 py-4 border-b border-border sticky top-0 bg-card z-10 flex items-center justify-between gap-3">
          <h2 id={titleId} className="text-lg font-semibold min-w-0">{title}</h2>
          <button type="button" className="btn btn-ghost btn-sm" onClick={onClose}>
            <X size={12} /> {m.common_close()}
          </button>
        </div>
        <div className="px-4 sm:px-6 py-5">{children}</div>
      </div>
    </div>
  );
}
