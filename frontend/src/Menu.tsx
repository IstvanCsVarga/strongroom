import { Fragment, useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent } from "react";
import { createPortal } from "react-dom";
import { character, shortcut, spoken } from "./hooks";

/** Entry is a line of a menu. It does what a button does, and is called the same. */
export type Entry = {
  label: string;
  run: () => void;
  /** keys are the shortcut for the same, as shortcut takes them. */
  keys?: string[];
  /** off is for what its button would not do now either, and why is what that button says about it. */
  off?: boolean;
  why?: string;
  /** danger is for what deletes. */
  danger?: boolean;
};

/** At is a place in the window. beside says that the pointer is there, so a menu goes next to that place and not over it. */
export type At = { x: number; y: number; beside?: boolean };

/** pointer is where the mouse was when it asked for a menu. */
export const pointer = (e: { clientX: number; clientY: number }): At => ({ x: e.clientX, y: e.clientY, beside: true });

/** under is where the menu goes that the keyboard has asked for: below what it is about. */
export const under = (e: Element): At => {
  const { left, bottom } = e.getBoundingClientRect();
  return { x: left, y: bottom };
};

/** asks tells whether a key is one that opens a menu: the menu key, or Shift+F10. */
export const asks = (e: { key: string; shiftKey: boolean }) => e.key === "ContextMenu" || (e.key === "F10" && e.shiftKey);

const edge = 4; // between a menu and the side of the window

type Props = {
  label: string; // what it is about
  at: At;
  /** entries come in groups, with a line between two of them. What is false is left out. */
  entries: (Entry | false | undefined)[][];
  close: () => void;
};

/**
 * Menu is what a right click opens. The page draws it, because the window may
 * not ask the system for one. It is a second way to what the buttons do, so
 * whatever they check and ask is checked and asked here as well.
 */
export function Menu({ label, at, entries, close }: Props) {
  const menu = useRef<HTMLDivElement>(null);
  const [place, setPlace] = useState(at);
  const latest = useRef(close);
  latest.current = close;
  const fresh = useRef(false); // nothing has been pressed since it was asked for
  const on = useRef(0); // the place of the entry that has the keyboard
  const lines = () => [...menu.current!.querySelectorAll<HTMLElement>("[role=menuitem]")];

  // Closing gives the keyboard back to what had it, unless it has gone elsewhere since.
  useLayoutEffect(() => {
    const here = menu.current!;
    const before = document.activeElement as HTMLElement | null;
    return () => {
      if (here.contains(document.activeElement)) before?.focus();
    };
  }, []);
  // It opens where it was asked for, as far as the window has room for it there.
  useLayoutEffect(() => {
    const { width, height } = menu.current!.getBoundingClientRect();
    const fit = (wanted: number, size: number, room: number) => {
      const most = room - size - edge;
      // Without room after the pointer it opens before it, as a menu of the system
      // does. Pushed back, it would have an entry under the pointer that nobody
      // has aimed at. Only where it fits on neither side is it pushed.
      if (at.beside && wanted > most && wanted - size >= edge) return wanted - size;
      return Math.max(edge, Math.min(wanted, most));
    };
    setPlace({ x: fit(at.x, width, innerWidth), y: fit(at.y, height, innerHeight) });
    lines()[0]?.focus({ preventScroll: true });
    fresh.current = true;
  }, [at]);
  // What it offers can change while it is open, and an entry that goes away takes
  // the keyboard along if it has it. Nothing says so, and a menu without the
  // keyboard gets no key any more. The entry that takes its place gets it then,
  // or the last one.
  useLayoutEffect(() => {
    const all = lines();
    const still = all.indexOf(document.activeElement as HTMLElement);
    if (still >= 0) on.current = still; // what has come or gone before it has moved it
    else if (document.activeElement === document.body) all[Math.min(on.current, all.length - 1)]?.focus({ preventScroll: true });
  });
  useEffect(() => {
    const here = menu.current!;
    const shut = () => latest.current();
    const elsewhere = (e: Event) => here.contains(e.target as Node) || shut();
    // On a Mac, Ctrl and a click are the other button of the mouse. WebKit asks
    // for the menu when the button goes down. The system shows none of its own,
    // so a click follows when the button comes up. That one is the end of the
    // press that has asked for the menu, and not for what is under the pointer:
    // it would open the vault whose menu this is.
    const pressed = () => (fresh.current = false);
    const late = (e: MouseEvent) => {
      if (!fresh.current || !e.ctrlKey) return;
      fresh.current = false;
      e.preventDefault();
      e.stopPropagation();
    };
    const dialogs = new MutationObserver(() => document.querySelector("dialog[open]") && shut());
    dialogs.observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ["open"] });
    document.addEventListener("pointerdown", pressed, true);
    document.addEventListener("keydown", pressed, true);
    document.addEventListener("click", late, true);
    document.addEventListener("pointerdown", elsewhere, true);
    document.addEventListener("contextmenu", elsewhere, true);
    // A vault that opens late takes the keyboard, and so may others. A menu
    // without it would get no key any more, not even Escape.
    document.addEventListener("focusin", elsewhere, true);
    window.addEventListener("blur", shut);
    window.addEventListener("resize", shut);
    // A right click selects a row, and the list may still move to show all of
    // it. Only what scrolls after that takes the menu away from its place. The
    // menu itself scrolls where the window is too small for all of it.
    const drawn = requestAnimationFrame(() => document.addEventListener("scroll", elsewhere, true));
    return () => {
      dialogs.disconnect();
      document.removeEventListener("pointerdown", pressed, true);
      document.removeEventListener("keydown", pressed, true);
      document.removeEventListener("click", late, true);
      document.removeEventListener("pointerdown", elsewhere, true);
      document.removeEventListener("contextmenu", elsewhere, true);
      document.removeEventListener("focusin", elsewhere, true);
      window.removeEventListener("blur", shut);
      window.removeEventListener("resize", shut);
      cancelAnimationFrame(drawn);
      document.removeEventListener("scroll", elsewhere, true);
    };
  }, []);

  const keys = (e: KeyboardEvent) => {
    // While it is open, no key is for what is behind it, as in a menu of the
    // system. That goes for the shortcuts beside its entries too: they are the
    // keys that do the same when no menu is open.
    e.stopPropagation();
    const all = lines();
    const from = all.indexOf(e.target as HTMLElement);
    const to = { ArrowDown: from + 1, ArrowUp: from - 1, Home: 0, End: -1 }[e.key];
    const leave = e.key === "Escape" || e.key === "Tab";
    // A letter goes to the next entry that starts with it, and around, as in a menu of the system.
    const letter = e.ctrlKey || e.metaKey || e.altKey ? "" : character(e.nativeEvent);
    const next = letter.length === 1 ? [...all.slice(from + 1), ...all.slice(0, from + 1)].find((line) => line.textContent.toLowerCase().startsWith(letter)) : undefined;
    if (to === undefined && !leave && !next) return; // Enter and Space press the button that has the keyboard
    e.preventDefault();
    if (leave) close();
    else (next ?? all.at(to! % all.length))?.focus();
  };
  const choose = (entry: Entry) => {
    if (entry.off) return;
    close();
    entry.run();
  };

  const groups = entries.map((group) => group.filter((entry) => !!entry)).filter((group) => group.length);
  // Not where it was asked for, in a part of the window that may clip it or take its keys.
  return createPortal(
    <div
      ref={menu}
      className="menu"
      role="menu"
      aria-label={label}
      style={{ left: place.x, top: place.y }}
      onKeyDown={keys}
      onFocus={(e) => (on.current = lines().indexOf(e.target as HTMLElement))}
      onContextMenu={(e) => {
        e.preventDefault(); // nor does the system have a menu for this one
        e.stopPropagation();
      }}
    >
      {/* An entry is told by what it is called, and not by its place or that of its group. Told by a place, the one
          that has the keyboard would turn into its neighbour when something before it goes away. */}
      {groups.flatMap((group, i) =>
        group.map((entry, j) => (
          <Fragment key={entry.label}>
            {i > 0 && j === 0 && <div role="separator" />}
            <button
              role="menuitem"
              tabIndex={-1}
              className={entry.danger ? "danger" : undefined}
              aria-disabled={entry.off}
              aria-keyshortcuts={entry.keys && spoken(...entry.keys)}
              title={entry.why}
              onPointerMove={(e) => e.currentTarget.focus({ preventScroll: true })}
              onClick={() => choose(entry)}
            >
              <span>{entry.label}</span>
              {entry.keys && <kbd aria-hidden="true">{shortcut(...entry.keys)}</kbd>}
            </button>
          </Fragment>
        )),
      )}
    </div>,
    document.body,
  );
}
