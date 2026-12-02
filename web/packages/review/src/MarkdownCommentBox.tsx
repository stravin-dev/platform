import {
  useImperativeHandle,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
  type ReactNode,
  type Ref,
} from "react";
import { MarkdownContent } from "@stravin/ui";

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

type FormatAction =
  | "quote"
  | "code"
  | "link"
  | "unordered-list"
  | "ordered-list"
  | "task-list"
  | "bold"
  | "italic";

interface FormatResult {
  nextValue: string;
  selectionStart: number;
  selectionEnd: number;
}

function applyMarkdownFormat(
  value: string,
  start: number,
  end: number,
  action: FormatAction,
): FormatResult {
  const before = value.slice(0, start);
  const selected = value.slice(start, end);
  const after = value.slice(end);

  const prefixLines = (prefixForLine: (index: number) => string): FormatResult => {
    const content = selected || "";
    const lines = content.split("\n");
    const formatted = lines.map((line, idx) => `${prefixForLine(idx)}${line}`).join("\n");
    const needsLeadingNewline = before.length > 0 && !before.endsWith("\n");
    const lead = needsLeadingNewline ? "\n" : "";
    const nextValue = `${before}${lead}${formatted}${after}`;
    const cursorPos = before.length + lead.length + formatted.length;
    return {
      nextValue,
      selectionStart: selected ? before.length + lead.length : cursorPos,
      selectionEnd: cursorPos,
    };
  };

  switch (action) {
    case "bold": {
      const inner = selected || "bold text";
      const nextValue = `${before}**${inner}**${after}`;
      return {
        nextValue,
        selectionStart: start + 2,
        selectionEnd: start + 2 + inner.length,
      };
    }
    case "italic": {
      const inner = selected || "italic text";
      const nextValue = `${before}_${inner}_${after}`;
      return {
        nextValue,
        selectionStart: start + 1,
        selectionEnd: start + 1 + inner.length,
      };
    }
    case "code": {
      if (selected.includes("\n")) {
        const wrapped = `\`\`\`\n${selected}\n\`\`\``;
        const nextValue = `${before}${wrapped}${after}`;
        return {
          nextValue,
          selectionStart: start + 4,
          selectionEnd: start + 4 + selected.length,
        };
      }
      const inner = selected || "code";
      const nextValue = `${before}\`${inner}\`${after}`;
      return {
        nextValue,
        selectionStart: start + 1,
        selectionEnd: start + 1 + inner.length,
      };
    }
    case "link": {
      const label = selected || "text";
      const inserted = `[${label}](url)`;
      const nextValue = `${before}${inserted}${after}`;
      const urlStart = start + label.length + 3;
      return {
        nextValue,
        selectionStart: urlStart,
        selectionEnd: urlStart + 3,
      };
    }
    case "quote":
      return prefixLines(() => "> ");
    case "unordered-list":
      return prefixLines(() => "- ");
    case "ordered-list":
      return prefixLines((idx) => `${idx + 1}. `);
    case "task-list":
      return prefixLines(() => "- [ ] ");
  }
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
  const [mode, setMode] = useState<"write" | "preview">("write");
  const [value, setValue] = useState(initialValue);
  const [submitting, setSubmitting] = useState(false);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);

  useImperativeHandle(
    composerRef,
    () => ({
      appendText(text: string) {
        setMode("write");
        setValue((prev) =>
          prev.trim().length > 0 ? `${prev.replace(/\n+$/, "")}\n\n${text}` : text,
        );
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

  const handleFormat = (action: FormatAction) => {
    if (mode !== "write" || isBusy) return;
    const el = textareaRef.current;
    const start = el?.selectionStart ?? value.length;
    const end = el?.selectionEnd ?? value.length;
    const { nextValue, selectionStart, selectionEnd } = applyMarkdownFormat(
      value,
      start,
      end,
      action,
    );
    setValue(nextValue);
    requestAnimationFrame(() => {
      if (!textareaRef.current) return;
      textareaRef.current.focus();
      textareaRef.current.setSelectionRange(selectionStart, selectionEnd);
    });
  };

  const toolbarBtnClass =
    "inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded text-text-muted transition-colors hover:bg-surface-elevated hover:text-text-primary disabled:cursor-not-allowed disabled:opacity-40";

  return (
    <form
      onSubmit={handleFormSubmit}
      onKeyDown={handleFormKeyDown}
      data-testid="markdown-comment-box"
      className="w-full"
    >
      <div className="overflow-hidden rounded-lg border border-border-subtle bg-surface">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle bg-surface-elevated/40 px-2 pt-2">
          <div role="tablist" aria-label="Comment editor mode" className="flex items-center gap-1">
            <button
              type="button"
              role="tab"
              aria-selected={mode === "write"}
              onClick={() => setMode("write")}
              className={`-mb-px cursor-pointer rounded-t-md border px-3 py-1.5 text-xs font-medium transition-colors ${
                mode === "write"
                  ? "border-border-subtle border-b-surface bg-surface text-text-primary"
                  : "border-transparent text-text-muted hover:text-text-primary"
              }`}
            >
              Write
            </button>
            <button
              type="button"
              role="tab"
              aria-selected={mode === "preview"}
              onClick={() => setMode("preview")}
              className={`-mb-px cursor-pointer rounded-t-md border px-3 py-1.5 text-xs font-medium transition-colors ${
                mode === "preview"
                  ? "border-border-subtle border-b-surface bg-surface text-text-primary"
                  : "border-transparent text-text-muted hover:text-text-primary"
              }`}
            >
              Preview
            </button>
          </div>

          <div
            role="toolbar"
            aria-label="Markdown formatting"
            className={`flex items-center gap-0.5 pb-1.5 ${mode === "preview" ? "invisible" : ""}`}
          >
            <button
              type="button"
              aria-label="Quote"
              title="Quote"
              disabled={mode !== "write" || isBusy}
              onClick={() => handleFormat("quote")}
              className={toolbarBtnClass}
            >
              <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="currentColor">
                <path d="M1.75 2.5h10.5a.75.75 0 0 1 0 1.5H1.75a.75.75 0 0 1 0-1.5Zm4 5h8.5a.75.75 0 0 1 0 1.5h-8.5a.75.75 0 0 1 0-1.5Zm0 5h8.5a.75.75 0 0 1 0 1.5h-8.5a.75.75 0 0 1 0-1.5ZM2.5 7.75v6a.75.75 0 0 1-1.5 0v-6a.75.75 0 0 1 1.5 0Z" />
              </svg>
            </button>
            <button
              type="button"
              aria-label="Code"
              title="Code"
              disabled={mode !== "write" || isBusy}
              onClick={() => handleFormat("code")}
              className={toolbarBtnClass}
            >
              <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="currentColor">
                <path d="m11.28 3.22 4.25 4.25a.75.75 0 0 1 0 1.06l-4.25 4.25a.749.749 0 0 1-1.275-.326.749.749 0 0 1 .215-.734L13.94 8l-3.72-3.72a.749.749 0 0 1 .326-1.275.749.749 0 0 1 .734.215Zm-6.56 0a.751.751 0 0 1 1.042.018.751.751 0 0 1 .018 1.042L2.06 8l3.72 3.72a.749.749 0 0 1-.326 1.275.749.749 0 0 1-.734-.215L.47 8.53a.75.75 0 0 1 0-1.06Z" />
              </svg>
            </button>
            <button
              type="button"
              aria-label="Link"
              title="Link"
              disabled={mode !== "write" || isBusy}
              onClick={() => handleFormat("link")}
              className={toolbarBtnClass}
            >
              <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="currentColor">
                <path d="m7.775 3.275 1.25-1.25a3.5 3.5 0 1 1 4.95 4.95l-2.5 2.5a3.5 3.5 0 0 1-4.95 0 .751.751 0 0 1 .018-1.042.751.751 0 0 1 1.042-.018 1.998 1.998 0 0 0 2.83 0l2.5-2.5a2.002 2.002 0 0 0-2.83-2.83l-1.25 1.25a.751.751 0 0 1-1.042-.018.751.751 0 0 1-.018-1.042Zm-4.69 9.64a1.998 1.998 0 0 0 2.83 0l1.25-1.25a.751.751 0 0 1 1.042.018.751.751 0 0 1 .018 1.042l-1.25 1.25a3.5 3.5 0 1 1-4.95-4.95l2.5-2.5a3.5 3.5 0 0 1 4.95 0 .751.751 0 0 1-.018 1.042.751.751 0 0 1-1.042.018 1.998 1.998 0 0 0-2.83 0l-2.5 2.5a1.998 1.998 0 0 0 0 2.83Z" />
              </svg>
            </button>

            <span aria-hidden="true" className="mx-1 h-4 w-px bg-border-subtle" />

            <button
              type="button"
              aria-label="Unordered list"
              title="Unordered list"
              disabled={mode !== "write" || isBusy}
              onClick={() => handleFormat("unordered-list")}
              className={toolbarBtnClass}
            >
              <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="currentColor">
                <path d="M5.75 2.5h8.5a.75.75 0 0 1 0 1.5h-8.5a.75.75 0 0 1 0-1.5Zm0 5h8.5a.75.75 0 0 1 0 1.5h-8.5a.75.75 0 0 1 0-1.5Zm0 5h8.5a.75.75 0 0 1 0 1.5h-8.5a.75.75 0 0 1 0-1.5ZM2 14a1 1 0 1 1 0-2 1 1 0 0 1 0 2Zm1-6a1 1 0 1 1-2 0 1 1 0 0 1 2 0ZM2 4a1 1 0 1 1 0-2 1 1 0 0 1 0 2Z" />
              </svg>
            </button>
            <button
              type="button"
              aria-label="Ordered list"
              title="Ordered list"
              disabled={mode !== "write" || isBusy}
              onClick={() => handleFormat("ordered-list")}
              className={toolbarBtnClass}
            >
              <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="currentColor">
                <path d="M5 3.25a.75.75 0 0 1 .75-.75h8.5a.75.75 0 0 1 0 1.5h-8.5A.75.75 0 0 1 5 3.25Zm0 5a.75.75 0 0 1 .75-.75h8.5a.75.75 0 0 1 0 1.5h-8.5A.75.75 0 0 1 5 8.25Zm0 5a.75.75 0 0 1 .75-.75h8.5a.75.75 0 0 1 0 1.5h-8.5a.75.75 0 0 1-.75-.75ZM.924 10.32a.5.5 0 0 1-.851-.525l.001-.001.001-.002.002-.004.007-.011c.009-.014.022-.034.039-.059.035-.05.087-.12.155-.199.135-.157.338-.35.604-.472.523-.238 1.246-.19 1.693.314.43.485.39 1.186.008 1.653-.217.266-.512.495-.774.687-.147.108-.282.2-.39.277H3a.5.5 0 0 1 0 1H.5a.5.5 0 0 1-.5-.5c0-.325.18-.578.347-.754.17-.18.397-.352.61-.51.23-.17.445-.336.588-.51.147-.18.144-.363.04-.48-.12-.136-.378-.18-.6-.08a.957.957 0 0 0-.312.248.948.948 0 0 0-.08.111l-.002.003ZM2 2.5h-.5a.5.5 0 0 0 0 1H2v2a.5.5 0 0 0 1 0V3a.5.5 0 0 0-.5-.5H2Z" />
              </svg>
            </button>
            <button
              type="button"
              aria-label="Task list"
              title="Task list"
              disabled={mode !== "write" || isBusy}
              onClick={() => handleFormat("task-list")}
              className={toolbarBtnClass}
            >
              <svg aria-hidden="true" viewBox="0 0 16 16" width="14" height="14" fill="currentColor">
                <path d="M2.5 2.75a.25.25 0 0 1 .25-.25h10.5a.25.25 0 0 1 .25.25v10.5a.25.25 0 0 1-.25.25H2.75a.25.25 0 0 1-.25-.25V2.75ZM2.75 1A1.75 1.75 0 0 0 1 2.75v10.5c0 .966.784 1.75 1.75 1.75h10.5A1.75 1.75 0 0 0 15 13.25V2.75A1.75 1.75 0 0 0 13.25 1H2.75Zm9.03 5.28a.751.751 0 0 0-.018-1.042.751.751 0 0 0-1.042-.018L6.75 9.19 5.28 7.72a.751.751 0 0 0-1.042.018.751.751 0 0 0-.018 1.042l2 2a.75.75 0 0 0 1.06 0l4.5-4.5Z" />
              </svg>
            </button>

            <span aria-hidden="true" className="mx-1 h-4 w-px bg-border-subtle" />

            <button
              type="button"
              aria-label="Bold"
              title="Bold"
              disabled={mode !== "write" || isBusy}
              onClick={() => handleFormat("bold")}
              className={toolbarBtnClass}
            >
              <span className="font-serif text-xs font-bold">B</span>
            </button>
            <button
              type="button"
              aria-label="Italic"
              title="Italic"
              disabled={mode !== "write" || isBusy}
              onClick={() => handleFormat("italic")}
              className={toolbarBtnClass}
            >
              <span className="font-serif text-xs italic">I</span>
            </button>
          </div>
        </div>

        <div className="p-3">
          {mode === "write" ? (
            <textarea
              ref={textareaRef}
              rows={5}
              value={value}
              disabled={isBusy}
              autoFocus={autoFocus}
              onChange={(e) => setValue(e.target.value)}
              onKeyDown={handleKeyDown}
              placeholder={placeholder}
              aria-label={ariaLabel}
              className="min-h-[116px] w-full resize-y rounded-md border border-border-subtle bg-canvas px-3 py-2 font-mono text-sm text-text-primary placeholder:text-text-muted outline-none focus:border-link"
            />
          ) : (
            <div
              data-testid="markdown-comment-preview"
              className="min-h-[116px] rounded-md border border-border-subtle/50 bg-canvas/40 px-3 py-2"
            >
              {isBlank ? (
                <p className="text-sm text-text-muted">Nothing to preview</p>
              ) : (
                <MarkdownContent content={value} />
              )}
            </div>
          )}
        </div>
      </div>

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
          className="cursor-pointer rounded-md bg-emerald-600 px-3.5 py-1.5 text-xs font-semibold text-white transition-colors hover:bg-emerald-500 disabled:cursor-not-allowed disabled:opacity-50"
        >
          {submitting ? pendingLabel : submitLabel}
        </button>
      </div>
    </form>
  );
}
