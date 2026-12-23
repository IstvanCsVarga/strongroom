import { createContext, useContext, useEffect, useId, useLayoutEffect, useRef, type ReactNode } from "react";
import { AppContext } from "./context";
import { character, mac } from "./hooks";

/** texts says whether something is a field with text of its own to select. A box to tick and a date have none. */
const texts = (it: EventTarget | null) => it instanceof HTMLTextAreaElement || (it instanceof HTMLInputElement && !["checkbox", "radio", "datetime-local"].includes(it.type));

/**
 * Behind are the vaults that have opened behind a dialog and wait in their tabs.
 * While a dialog is open, a screen reader hears nothing from the rest of the
 * window, so only the dialog can say that.
 */
export const Behind = createContext<string[]>([]);

/**
 * lately says whether a dialog of the window has gone within the last half second. Nobody sees in less time that
 * it has, so a key that is pressed then was meant for the dialog, such as Escape by somebody who wants to get out
 * of one that waits for Go and closes by itself just then. A clock that was set back since says nothing about that.
 */
export const lately = ({ at }: { at: number }) => Date.now() >= at && Date.now() - at < 500;

/** Dialog covers the window until it is closed, also with Escape. While it has to stay, nothing closes it. */
export function Dialog({ title, close, stay = false, children }: { title: string; close: () => void; stay?: boolean; children: ReactNode }) {
  const dialog = useRef<HTMLDialogElement>(null);
  const id = useId();
  const behind = useContext(Behind);
  const { gone } = useContext(AppContext);
  useLayoutEffect(() => {
    dialog.current!.showModal();
    return () => {
      gone.at = Date.now();
      dialog.current?.close(); // gives the focus back to where it was
    };
  }, []);
  // The key that selects everything is a field's, for its own text. Anywhere else the browser would mark all the
  // text of the dialog with it. That is also so where nothing has the keyboard, as after a click on that text, so
  // the window is listened to and not the dialog.
  useEffect(() => {
    const all = (e: KeyboardEvent) => {
      if ((mac ? e.metaKey : e.ctrlKey) && !e.altKey && !e.shiftKey && character(e) === "a" && !texts(e.target)) e.preventDefault();
    };
    window.addEventListener("keydown", all);
    return () => window.removeEventListener("keydown", all);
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
