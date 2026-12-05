import {
  useEffect,
  useId,
  useRef,
  type FormEventHandler,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from "react";
import { Button } from "./components";

export type ModalDialogSize = "sm" | "md" | "lg";
export type ModalDialogTitleVariant = "default" | "danger";
export type ModalDialogPlacement = "center" | "top";

export interface ModalDialogProps {
  open: boolean;
  onClose: () => void;
  title?: ReactNode;
  titleIcon?: ReactNode;
  titleVariant?: ModalDialogTitleVariant;
  size?: ModalDialogSize;
  footer?: ReactNode;
  onSubmit?: FormEventHandler<HTMLFormElement>;
  children: ReactNode;
  ariaLabel?: string;
  closeLabel?: string;
  placement?: ModalDialogPlacement;
  className?: string;
  bodyClassName?: string;
}

const SIZE_CLASSES: Record<ModalDialogSize, string> = {
  sm: "w-[min(28rem,92vw)]",
  md: "w-[min(32rem,92vw)]",
  lg: "w-[min(48rem,92vw)]",
};

const PLACEMENT_CLASSES: Record<ModalDialogPlacement, string> = {
  center: "m-auto",
  top: "mx-auto mt-2.5 mb-auto",
};

const CLOSED_BY_ATTR = { closedby: "any" } as Record<string, string>;

function supportsNativeClosedBy(): boolean {
  return typeof HTMLDialogElement !== "undefined" && "closedBy" in HTMLDialogElement.prototype;
}

/**
 * Shared top-layer native <dialog> primitive backed by tokens.css dialog:modal
 * and dialog::backdrop rules. Manages showModal()/close() lifecycle, Escape
 * dismissal, backdrop light-dismiss (closedby="any" + fallback), and accessible
 * heading/label wiring.
 */
export function ModalDialog({
  open,
  onClose,
  title,
  titleIcon,
  titleVariant = "default",
  size = "md",
  footer,
  onSubmit,
  children,
  ariaLabel,
  closeLabel = "Close dialog",
  placement = "center",
  className = "",
  bodyClassName,
}: ModalDialogProps) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  const openRef = useRef(open);
  openRef.current = open;
  const pressedBackdropRef = useRef(false);
  const sawPointerDownRef = useRef(false);

  useEffect(() => {
    if (!open) return;
    const dialog = dialogRef.current;
    if (!dialog) return;

    if (!dialog.open) {
      if (typeof dialog.showModal === "function") {
        dialog.showModal();
      } else {
        dialog.setAttribute("open", "");
      }
    }

    return () => {
      if (dialog.open) {
        if (typeof dialog.close === "function") {
          dialog.close();
        } else {
          dialog.removeAttribute("open");
        }
      }
    };
  }, [open]);

  if (!open) return null;

  const hasTitle = title !== undefined && title !== null;
  const borderClass =
    titleVariant === "danger" ? "border-danger-fg/50" : "border-border-subtle";
  const titleColorClass =
    titleVariant === "danger" ? "text-danger-fg" : "text-text-primary";

  const handleNativeClose = () => {
    if (openRef.current) {
      onClose();
    }
  };

  const handlePointerDown = (event: ReactPointerEvent<HTMLDialogElement>) => {
    sawPointerDownRef.current = true;
    pressedBackdropRef.current = event.target === dialogRef.current;
  };

  const handleClick = (event: ReactMouseEvent<HTMLDialogElement>) => {
    const wasBackdropPress = !sawPointerDownRef.current || pressedBackdropRef.current;
    sawPointerDownRef.current = false;
    pressedBackdropRef.current = false;

    if (supportsNativeClosedBy()) return;
    if (event.target === dialogRef.current && wasBackdropPress) {
      onClose();
    }
  };

  const handleKeyDown = (event: ReactKeyboardEvent<HTMLDialogElement>) => {
    const dialog = dialogRef.current;
    if (
      event.key === "Escape" &&
      !event.defaultPrevented &&
      (!dialog || typeof dialog.showModal !== "function")
    ) {
      event.preventDefault();
      onClose();
    }
  };

  const content = (
    <>
      {hasTitle && (
        <div className="flex items-center justify-between gap-3 border-b border-border-subtle px-5 py-4">
          <div className="flex items-center gap-2.5">
            {titleIcon}
            <h1 id={titleId} className={`font-display text-base font-semibold ${titleColorClass}`}>
              {title}
            </h1>
          </div>
          <Button size="sm" variant="ghost" onClick={onClose} aria-label={closeLabel}>
            Close
          </Button>
        </div>
      )}

      <div className={bodyClassName ?? (hasTitle ? "px-5 py-4" : "")}>{children}</div>

      {footer !== undefined && footer !== null && (
        <div className="flex items-center justify-end gap-2 border-t border-border-subtle px-5 py-3">
          {footer}
        </div>
      )}
    </>
  );

  return (
    <dialog
      ref={dialogRef}
      {...CLOSED_BY_ATTR}
      aria-labelledby={hasTitle ? titleId : undefined}
      aria-label={!hasTitle ? ariaLabel : undefined}
      onClose={handleNativeClose}
      onPointerDown={handlePointerDown}
      onClick={handleClick}
      onKeyDown={handleKeyDown}
      className={`${PLACEMENT_CLASSES[placement]} ${SIZE_CLASSES[size]} rounded-xl border ${borderClass} bg-surface p-0 text-text-primary shadow-2xl ${className}`.trim()}
    >
      {onSubmit ? (
        <form onSubmit={onSubmit} className="flex flex-col">
          {content}
        </form>
      ) : (
        <div className="flex flex-col">{content}</div>
      )}
    </dialog>
  );
}
