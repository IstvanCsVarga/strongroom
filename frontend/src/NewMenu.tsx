import { useEffect, useRef, useState } from "react";
import * as Icon from "./icons";
import { Menu, under, type At, type Entry } from "./Menu";

const label = "Create something else";

/** NewMenu is the small button beside "New secret", with a menu of what else a vault can get. */
export function NewMenu({ entries }: { entries: Entry[] }) {
  const [at, setAt] = useState<At | null>(null);
  const button = useRef<HTMLButtonElement>(null);
  const open = useRef(false);
  open.current = !!at;
  // A press outside of the menu closes it, also one on this button, and the click at the end of that press would
  // open it again. This listener is there before the menu's own, so it hears of the press while the menu is open.
  const closing = useRef(false);
  useEffect(() => {
    const pressed = (e: Event) => (closing.current = open.current && button.current!.contains(e.target as Node));
    document.addEventListener("pointerdown", pressed, true);
    return () => document.removeEventListener("pointerdown", pressed, true);
  }, []);
  return (
    <>
      <button
        ref={button}
        className="quiet"
        aria-label={label}
        title={label}
        aria-haspopup="menu"
        aria-expanded={!!at}
        onClick={(e) => {
          // A click of the keyboard is the end of no press: e.detail counts the clicks of a pointer. The last press
          // on this button may have ended somewhere else, and then no click has come for it.
          if (!closing.current || !e.detail) setAt(under(e.currentTarget));
          closing.current = false;
        }}
      >
        <Icon.Chevron />
      </button>
      {at && <Menu label={label} at={at} entries={[entries]} close={() => setAt(null)} />}
    </>
  );
}
