import {
  useImperativeHandle,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
  type ReactNode,
  type Ref,
} from "react";
import { MarkdownEditor, type MarkdownEditorMode } from "@stravin/ui";

export interface MarkdownCommentBoxHandle {
  appendText: (text: string) => void;
  focus: () => void;
}

export interface MarkdownCommentBoxFooterContext {
  value: string;
  trimmedValue: string;
  isBlank: boolean;
  isBusy: boolean;
  clear: () => void;
}

export interface MarkdownCommentBoxProps {
  onSubmit: (body: string) => Promise<void> | void;
  onCancel?: () => void;
  renderFooterActions?: (context: MarkdownCommentBoxFooterContext) => ReactNode;
  initialValue?: string;
  disabled?: boolean;
  placeholder?: string;
  submitLabel?: string;
  submittingLabel?: string;
  allowEmptySubmit?: boolean;
  ariaLabel?: string;
  autoFocus?: boolean;
  composerRef?: Ref<MarkdownCommentBoxHandle>;
}

export function MarkdownCommentBox({
  onSubmit,
  onCancel,
  renderFooterActions,
  initialValue = "",
  disabled = false,
  placeholder = "Add your comment here, be kind",
  submitLabel = "Comment",
  submittingLabel,
  allowEmptySubmit = false,
  ariaLabel = "Comment body",
  autoFocus = false,
  composerRef,
}: MarkdownCommentBoxProps) {
  const [mode, setMode] = useState<MarkdownEditorMode>("write");
  const [value, setValue] = useState(initialValue);
  const [submitting, setSubmitting] = useState(false);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);

  useImperativeHandle(
    composerRef,
    () => ({
      appendText(text: string) {
        setMode("write");
        setValue((prev) => {
          if (prev.trim().length === 0) return text;
          let end = prev.length;
          while (end > 0 && prev.charCodeAt(end - 1) === 10) end -= 1;
          return `${prev.slice(0, end)}\n\n${text}`;
        });
        const focusEnd = () => {
          const el = textareaRef.current;
          if (!el) return;
          el.focus();
          const end = el.value.length;
          el.setSelectionRange(end, end);
        };
        focusEnd();
        requestAnimationFrame(focusEnd);
      },
      focus() {
        setMode("write");
        textareaRef.current?.focus();
        requestAnimationFrame(() => textareaRef.current?.focus());
      },
    }),
    [],
  );

  const isBlank = value.trim().length === 0;
  const canSubmit = allowEmptySubmit || !isBlank;
  const isBusy = disabled || submitting;
  const pendingLabel =
    submittingLabel ?? (submitLabel === "Comment" ? "Commenting…" : "Saving…");

  const submitComment = async () => {
    const trimmed = value.trim();
    if ((!allowEmptySubmit && !trimmed) || isBusy) return;
    setSubmitting(true);
    try {
      await onSubmit(allowEmptySubmit ? value : trimmed);
      if (!onCancel) {
        setValue("");
      }
      setMode("write");
    } catch {
      // Caller handles displaying inline error; keep draft intact.
    } finally {
      setSubmitting(false);
    }
  };

  const handleFormSubmit = (event: FormEvent) => {
    event.preventDefault();
    void submitComment();
  };

  const handleFormKeyDown = (event: KeyboardEvent<HTMLFormElement>) => {
    if (event.key === "Escape" && onCancel && !isBusy) {
      event.preventDefault();
      onCancel();
    }
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if ((event.metaKey || event.ctrlKey) && event.key === "Enter") {
      event.preventDefault();
      void submitComment();
    } else if (event.key === "Escape" && onCancel && !isBusy) {
      event.preventDefault();
      onCancel();
    }
  };

  return (
    <form
      onSubmit={handleFormSubmit}
      onKeyDown={handleFormKeyDown}
      data-testid="markdown-comment-box"
      className="w-full"
    >
      <MarkdownEditor
        value={value}
        onChange={setValue}
        mode={mode}
        onModeChange={setMode}
        disabled={isBusy}
        placeholder={placeholder}
        ariaLabel={ariaLabel}
        tabListAriaLabel="Comment editor mode"
        previewTestId="markdown-comment-preview"
        autoFocus={autoFocus}
        onKeyDown={handleKeyDown}
        textareaRef={textareaRef}
      />

      <div className="mt-2.5 flex items-center justify-end gap-2">
        {onCancel && (
          <button
            type="button"
            disabled={isBusy}
            onClick={onCancel}
            className="cursor-pointer rounded-md border border-border-subtle bg-surface-elevated/60 px-3.5 py-1.5 text-xs font-medium text-text-primary transition-colors hover:bg-surface-elevated disabled:cursor-not-allowed disabled:opacity-50"
          >
            Cancel
          </button>
        )}
        {renderFooterActions?.({
          value,
          trimmedValue: value.trim(),
          isBlank,
          isBusy,
          clear: () => {
            setValue("");
            setMode("write");
          },
        })}
        <button
          type="submit"
          disabled={!canSubmit || isBusy}
          className="cursor-pointer rounded-md bg-status-success-emphasis px-3.5 py-1.5 text-xs font-semibold text-white transition-colors hover:bg-status-success disabled:cursor-not-allowed disabled:opacity-50"
        >
          {submitting ? pendingLabel : submitLabel}
        </button>
      </div>
    </form>
  );
}
