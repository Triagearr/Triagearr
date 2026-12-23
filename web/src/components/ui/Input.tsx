import { createContext, forwardRef, useContext, type InputHTMLAttributes } from "react";
import { cn } from "@/lib/cn";

// Lets a field row tie its <label> to whichever Input it wraps, however deep.
export const FieldIdContext = createContext<string | undefined>(undefined);

export const Input = forwardRef<HTMLInputElement, InputHTMLAttributes<HTMLInputElement>>(
  ({ className, ...props }, ref) => {
    const fieldId = useContext(FieldIdContext);
    return (
    <input
      id={fieldId}
      ref={ref}
      className={cn(
        "flex h-9 w-full rounded-md border border-input bg-background px-3 py-1 text-sm shadow-sm transition-colors placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50",
        className,
      )}
      {...props}
    />
    );
  },
);
Input.displayName = "Input";
