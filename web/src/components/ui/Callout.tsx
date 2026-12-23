import type { ReactNode } from "react";
import { cn } from "@/lib/cn";

export function Callout({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <div className={cn("rounded-md border border-destructive/30 bg-destructive/10 p-3 text-sm text-destructive", className)}>
      {children}
    </div>
  );
}
