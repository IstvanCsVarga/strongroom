import { useContext, useEffect, useRef, useState, type KeyboardEvent } from "react";
import { AppContext } from "./context";

/** sizes are the narrowest and the widest that the panes can be, as Go has them, and what the list between them keeps. */
export const sizes = { sidebar: [200, 480], details: [300, 2000], list: 360 } as const;

const step = 16; // of an arrow key

type Props = {
  label: string;
  value: number; // the width now
  min: number;
  max: number;
  left?: boolean; // the edge is on the left of what it sizes, which gets wider when it goes that way
  /** follow is called with every width that a drag comes to, and with null if it has changed nothing. */
  follow: (width: number | null) => void;
  /** keep is called at the end of a drag and after a key. 0 is for the width that there is without one. */
  keep: (width: number) => void;
};

/** Edge is a line that the pointer or the arrow keys move, to make what is beside it wider or narrower. */
export function Edge({ label, value, min, max, left, follow, keep }: Props) {
  const from = useRef<{ x: number; width: number; to: number } | null>(null); // where a drag has begun, and how far it has come
  const [dragged, setDragged] = useState(false);
  // What it sizes can go away in the middle of a drag, as the details do on Escape. Nobody lets go of it then.
  useEffect(() => () => void (from.current && follow(null)), []);
  const fit = (width: number) => Math.round(Math.max(min, Math.min(max, width)));
  const way = left ? -1 : 1;
  const end = () => {
    const drag = from.current;
    if (!drag) return;
    from.current = null;
    setDragged(false);
    if (drag.to === drag.width) follow(null);
    else keep(drag.to);
  };
  const keys = (e: KeyboardEvent) => {
    const to = { ArrowLeft: fit(value - way * step), ArrowRight: fit(value + way * step), Home: min, End: max, Enter: 0 }[e.key];
    if (to === undefined || e.metaKey || e.ctrlKey || e.altKey) return;
    e.preventDefault(); // scrolling
    e.stopPropagation(); // a list has its own use for these keys
    if (to !== value) keep(to); // a window that is too small for what was chosen leaves that as it is
  };
  return (
    <div
      role="separator"
      className="edge"
      aria-orientation="vertical"
      aria-label={label}
      aria-valuenow={value}
      aria-valuemin={min}
      aria-valuemax={max}
      aria-valuetext={`${value} pixels`} // or a screen reader says a share of the way from the least to the most
      tabIndex={0}
      data-dragged={dragged || undefined}
      onMouseDown={(e) => e.preventDefault()} // which would select the text that the pointer passes, and take the keyboard from where it is
      onPointerDown={(e) => {
        if (e.button) return;
        e.currentTarget.setPointerCapture(e.pointerId); // the pointer gets ahead of the edge, and stays its own
        from.current = { x: e.clientX, width: value, to: value };
        setDragged(true);
      }}
      onPointerMove={(e) => {
        const drag = from.current;
        if (!drag) return;
        const to = fit(drag.width + way * (e.clientX - drag.x));
        if (to === drag.to) return;
        drag.to = to;
        follow(to);
      }}
      onPointerUp={end}
      onPointerCancel={end}
      onLostPointerCapture={end} // the end of a drag can get lost, and the edge would follow a pointer with no button down
      onDoubleClick={() => keep(0)}
      onKeyDown={keys}
    />
  );
}

/**
 * useDragged holds what the user drags, and what they have let go of until Go
 * has it. Nothing is written before that. Go gets one at a time: somebody who
 * holds an arrow key down is ahead of it, and two saves that are on their way
 * at once can arrive in the other order. Of what has come meanwhile, only the
 * last is saved then. about names what a T sizes, where that is not one thing.
 */
export function useDragged<T>(save: (to: T) => PromiseLike<void>, about: (to: T) => string = () => "") {
  const app = useContext(AppContext);
  const [dragged, follow] = useState<T | null>(null);
  const held = useRef<T | null>(null); // what they have let go of last
  const busy = useRef(false); // one is on its way to Go
  const waiting = useRef(new Map<string, T>());
  const send = (to: T) => {
    busy.current = true;
    const done = () => {
      busy.current = false;
      const [next] = waiting.current;
      // By then the user may have hold of it again.
      if (!next) return follow((now) => (now === held.current ? null : now));
      waiting.current.delete(next[0]);
      send(next[1]);
    };
    void app.save(save(to)).then(done, (e) => {
      done();
      app.fail(e);
    });
  };
  const keep = (to: T) => {
    follow(to);
    held.current = to;
    if (busy.current) waiting.current.set(about(to), to);
    else send(to);
  };
  return { dragged, follow, keep };
}
