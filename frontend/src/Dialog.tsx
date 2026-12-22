import { createContext, useContext, useId, useLayoutEffect, useRef, type ReactNode } from "react";

/**
 * Behind are the vaults that have opened behind a dialog and wait in their tabs.
 * While a dialog is open, a screen reader hears nothing from the rest of the
 * window, so only the dialog can say that.
 */
export const Behind = createContext<string[]>([]);

/** Dialog covers the window until it is closed, also with Escape. While it has to stay, nothing closes it. */
export function Dialog({ title, close, stay = false, children }: { title: string; close: () => void; stay?: boolean; children: ReactNode }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const id = useId();
  const behind = useContext(Behind);
  useLayoutEffect(() => {
    dialog.current!.showModal();
    return () => dialog.current?.close(); // gives the focus back to where it was
  }, []);
  return (
    <dialog
      ref={dialog}
      aria-labelledby={id}
      onCancel={(e) => stay && e.preventDefault()}
      // Not every browser asks before Escape closes it.
      onClose={() => dialog.current?.open || (stay ? dialog.current?.showModal() : close())}
    >
      <h2 id={id}>{title}</h2>
      {children}
      {/* Not a status: each dialog has one of its own, for what it does. */}
      <div className="unseen" aria-live="polite">
        {behind.map((vault) => (
          <p key={vault}>{vault} is open in its tab.</p>
        ))}
      </div>
    </dialog>
  );
}
