import type { CancellablePromise } from "@wailsio/runtime";
import { useCallback, useEffect, useRef, useState } from "react";
import { problem, service, until, type Problem, type Progress } from "./api";

/** visible is how long a secret is shown, in milliseconds. */
export const visible = 30_000;

export type Loaded<T> = { value?: T; problem?: Problem; busy: boolean; reload: () => void };

type Answer<T> = { key: string; again: string; value?: T; problem?: Problem; busy: boolean };

/**
 * useLoad loads something, and again whenever key or again changes or reload is
 * called. An empty key stands for nothing. It drops answers that nobody waits
 * for any more, and never returns what was loaded for another key. If only again
 * has changed, it returns the old value until there is a new one.
 *
 * It also loads again when looks changes. That only asks whether the answer is
 * another one by now, as reload does: what there is stays until then, also a
 * problem.
 */
export function useLoad<T>(key: string, load: () => CancellablePromise<T>, { again = "", wait = 0, looks = 0 } = {}): Loaded<T> {
  const [answer, setAnswer] = useState<Answer<T>>({ key, again, busy: true });
  const [tries, setTries] = useState(0);
  const now = answer.key !== key ? { busy: true } : answer.again !== again ? { value: answer.value, busy: true } : answer;
  useEffect(() => {
    if (!key) return;
    setAnswer({ ...now, key, again, busy: true });
    const stop = new AbortController();
    const timer = setTimeout(() => {
      until(stop.signal, load()).then(
        (value) => stop.signal.aborted || setAnswer({ key, again, value, busy: false }),
        (e) => stop.signal.aborted || setAnswer({ key, again, problem: problem(e), busy: false }),
      );
    }, wait);
    return () => {
      clearTimeout(timer);
      stop.abort();
    };
  }, [key, again, tries, looks]);
  const reload = useCallback(() => setTries((n) => n + 1), []);
  return { ...now, reload };
}

/**
 * useFar asks Go twice a second how far the copy or the import has come that
 * runs, or what else tell is about. What Go has said of one is not about the
 * next, so it is forgotten at the end.
 */
export function useFar(busy: boolean, tell = service.Creating) {
  const [far, setFar] = useState<Progress>();
  useEffect(() => {
    if (!busy) return;
    const stop = new AbortController();
    const ask = () => void until(stop.signal, tell()).then(setFar, () => {}); // nobody waits for it any more
    ask();
    const timer = setInterval(ask, 500);
    return () => {
      clearInterval(timer);
      stop.abort();
      setFar(undefined);
    };
  }, [busy]);
  return busy ? far : undefined;
}

/**
 * useCalls says whether a call that during was given is still on its way, for a button that marks that. A press
 * is not held back, so there can be several: it is busy until the last of them has ended, with an answer or with
 * an error. during returns the call as it got it.
 */
export function useCalls() {
  const [open, setOpen] = useState(0);
  const during = <T>(call: Promise<T>) => {
    const ended = () => setOpen((n) => n - 1);
    setOpen((n) => n + 1);
    call.then(ended, ended);
    return call;
  };
  return { busy: open > 0, during };
}

/**
 * useSearch returns what matches a query, or null if that is everything. While
 * the user types, and while changes make it search again, it keeps the last
 * answer, so that lists don't flicker. It is settled if that is the answer to
 * what is asked now.
 */
export function useSearch(query: string, find: () => CancellablePromise<string[] | null>, changes: unknown[]) {
  const about = [query, ...changes];
  const [answer, setAnswer] = useState<{ found: Set<string> | null; problem?: Problem; about: unknown[] }>({ found: null, about });
  const last = useRef("");
  useEffect(() => {
    const typing = query !== last.current;
    last.current = query;
    if (!query.trim()) {
      setAnswer({ found: null, about });
      return;
    }
    const stop = new AbortController();
    const timer = setTimeout(() => {
      until(stop.signal, find()).then(
        (names) => stop.signal.aborted || setAnswer({ found: new Set(names), about }),
        (e) => stop.signal.aborted || setAnswer(({ found }) => ({ found, problem: problem(e), about })),
      );
    }, typing ? 50 : 0); // what arrives meanwhile must not put it off again and again
    return () => {
      clearTimeout(timer);
      stop.abort();
    };
  }, about);
  return { ...answer, settled: about.every((it, i) => it === answer.about[i]) };
}

/**
 * useWhen returns a function that has act run now, or as soon as ready is true.
 * That is off if the user has changed what it is about by then.
 */
export function useWhen(ready: boolean, about: string, act: () => void) {
  const [asked, setAsked] = useState<{ about: string } | null>(null);
  useEffect(() => {
    if (!asked || !ready) return;
    setAsked(null);
    if (asked.about === about) act();
  }, [asked, ready, about]);
  return () => setAsked({ about });
}

/**
 * useNearbyFocus gives the keyboard to something nearby when what has it goes
 * away, if possible to what says the same. Without a mouse, people would be back
 * at the start of the window.
 */
export function useNearbyFocus() {
  useEffect(() => {
    let last: Element[] = []; // what the user has used last, and everything around it
    let moving = false; // that is not the user's doing
    const there = (e: Element) => e.isConnected && !e.closest("[hidden]");
    const note = (e: Event) => {
      if (moving) return;
      const around: Element[] = [];
      for (let at = e.target as Element | null; at; at = at.parentElement) around.push(at);
      if (!around.some((e) => e.matches("dialog, [role=menu]"))) last = around; // dialogs and menus hand it back themselves
    };
    const look = () => {
      const now = document.activeElement;
      if ((now && now !== document.body && there(now)) || !last.length || there(last[0])) return;
      for (const part of last) {
        const near = [part, ...part.querySelectorAll("*")].filter((e) => there(e) && (e as HTMLElement).tabIndex >= 0);
        const next = near.find((e) => e.textContent && e.textContent === last[0].textContent) ?? near[0];
        if (!next) continue;
        moving = true;
        (next as HTMLElement).focus();
        moving = false;
        return;
      }
    };
    const changes = new MutationObserver(look);
    changes.observe(document.body, { subtree: true, childList: true });
    addEventListener("focusin", note);
    addEventListener("pointerdown", note);
    return () => {
      changes.disconnect();
      removeEventListener("focusin", note);
      removeEventListener("pointerdown", note);
    };
  }, []);
}

export const mac = navigator.userAgent.includes("Mac");

/** character is what a key types, or would on a keyboard with Latin letters. */
export const character = (e: KeyboardEvent) =>
  e.key.length > 1 || e.key <= "~" ? e.key.toLowerCase() : e.code === "Comma" ? "," : e.code.replace("Key", "").toLowerCase();

/**
 * useKeys runs what belongs to a shortcut, such as "mod+k". Dialogs come first.
 * A key that is held down comes again and again, and what runs can tell by the event.
 */
export function useKeys(keys: Record<string, (e: KeyboardEvent) => void>) {
  const latest = useRef(keys);
  latest.current = keys;
  useEffect(() => {
    const pressed = (e: KeyboardEvent) => {
      const name = [
        (mac ? e.metaKey : e.ctrlKey) && "mod",
        mac && e.ctrlKey && "ctrl",
        e.altKey && "alt",
        e.shiftKey && "shift",
        character(e),
      ]
        .filter(Boolean)
        .join("+");
      const run = latest.current[name];
      if (!run || document.querySelector("dialog[open]")) return;
      e.preventDefault();
      run(e);
    };
    window.addEventListener("keydown", pressed);
    return () => window.removeEventListener("keydown", pressed);
  }, []);
}

/**
 * useOnePress lets one press of Enter be one action in the whole window. Enter presses again and again while it
 * is held, and the keyboard can have gone on to something else by then, when what had it went away: nobody has
 * pressed the key for that. So nothing in the page hears of Enter while it is still down, except a field of
 * several lines, where it makes lines.
 */
export function useOnePress() {
  useEffect(() => {
    const held = (e: KeyboardEvent) => {
      if (e.key !== "Enter" || !e.repeat || e.target instanceof HTMLTextAreaElement) return;
      e.preventDefault();
      e.stopPropagation();
    };
    document.addEventListener("keydown", held, true);
    return () => document.removeEventListener("keydown", held, true);
  }, []);
}

/**
 * unheld keeps Enter from pressing a button while the key is still down. Enter presses again and again while it is
 * held, and the keyboard can come to a button meanwhile, when what had it goes away. Nobody has pressed the key
 * for that button then.
 */
export const unheld = (e: Pick<KeyboardEvent, "key" | "repeat" | "preventDefault">) => {
  if (e.key === "Enter" && e.repeat) e.preventDefault();
};

/** enter goes to a field, ready to replace what it says. */
export const enter = (field: HTMLInputElement | null) => {
  field?.focus();
  field?.select(); // which alone does not give it the focus
};

/** shortcut writes a shortcut the way the system does. */
export const shortcut = (...keys: string[]) =>
  mac ? keys.map((k) => ({ mod: "⌘", shift: "⇧" })[k] ?? k).join("") : keys.map((k) => ({ mod: "Ctrl", shift: "Shift" })[k] ?? k).join("+");

/** spoken writes the same shortcut the way aria-keyshortcuts takes it, which is how a screen reader gets to say it. */
export const spoken = (...keys: string[]) => keys.map((k) => ({ mod: mac ? "Meta" : "Control", shift: "Shift" })[k] ?? k).join("+");
