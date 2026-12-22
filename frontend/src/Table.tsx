import { useContext, useId, useImperativeHandle, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode, type Ref } from "react";
import { Kind, service, type Item } from "./api";
import { AppContext } from "./context";
import { Edge, useDragged } from "./Edge";
import { away, moment, validity } from "./format";
import { character, mac } from "./hooks";
import * as Icon from "./icons";
import { columns as all, id, tagged, type Column, type Order } from "./items";
import { asks, pointer, under, type At } from "./Menu";

const height = 32; // of a row, as in the style sheet
const spare = 8; // rows above and below what can be seen
const least = 186; // of the width for names
const enough = 240; // for most of them
const rest = 58; // the button for copying and the space on the left, as in the style sheet
const widest = 480; // that the user can make a column, as Go has it

type Size = "width" | "wide";

const cells: Record<Column, (i: Item) => { text?: string; title?: string; level?: string }> = {
  expires: (i) => {
    const until = validity(i);
    const [from, to] = [moment(i.notBefore), moment(i.expires)];
    return { ...until, title: until ? `${from && `From ${from} `}${to && `until ${to}`}` : "" };
  },
  updated: (i) => ({ text: away(i.updated), title: moment(i.updated) }),
  created: (i) => ({ text: away(i.created), title: moment(i.created) }),
  type: (i) => ({ text: i.contentType, title: i.contentType }),
  tags: (i) => ({ text: tagged(i), title: tagged(i) }),
};

export type TableHandle = {
  focus: () => void;
  /** enter also selects something, if nothing is. */
  enter: () => void;
};

type Props = {
  vault: string;
  items: Item[];
  busy: boolean; // more of them may come
  asked: string; // what the user wants to see: a search, a kind, an order
  columns: Column[]; // besides the name
  choose: () => void; // other columns
  order: Order;
  sort: (o: Order) => void;
  selected: string; // the row that the keyboard is on: the selected one, or of several the one that was selected last
  several: ReadonlySet<string>; // all the selected rows, if there is more than one
  /** select is for one row alone, or with all of them for several, of which it is the last. */
  select: (item: string, all?: ReadonlySet<string>) => void;
  /** menu is called for the menu of an item, which is the selected one by then, or without an item for the menu of several. */
  menu: (item: string, at: At) => void;
  handle: Ref<TableHandle>;
  children: ReactNode; // what to show without any items
};

const find = (items: Item[], it: string) => (it ? items.findIndex((i) => id(i) === it) : -1);

/** Table draws only the rows that can be seen, so that size does not matter. */
export function Table({ vault, items, busy, asked, columns, choose, order, sort, selected, several, select, menu, handle, children }: Props) {
  const app = useContext(AppContext);
  const box = useRef<HTMLDivElement>(null);
  const [view, setView] = useState({ top: 0, height: 800, width: 0 });
  const rowId = useId();
  const at = find(items, selected);
  const place = useRef(-1); // the row to go on from, also after the details are closed
  if (at >= 0) place.current = at;
  const start = useRef(""); // of several rows, the one that Shift selects from
  const pointed = useRef(""); // the item under the pointer

  // An effect that comes later would still be measuring when the table is gone.
  useLayoutEffect(() => {
    const measure = () => setView({ top: box.current!.scrollTop, height: box.current!.clientHeight, width: box.current!.clientWidth });
    const observer = new ResizeObserver(measure);
    observer.observe(box.current!);
    return () => observer.disconnect();
  }, []);

  const scroll = (top: number) => {
    box.current!.scrollTop = top;
    setView({ ...view, top: box.current!.scrollTop });
  };
  const reveal = (row: number) => {
    const from = box.current!.scrollTop;
    // The head covers the first line of what can be seen.
    const to = Math.min(row * height, Math.max(from, (row + 2) * height - view.height));
    if (to !== from) scroll(to);
  };
  const go = (to: number) => {
    if (!items.length) return;
    const row = Math.max(0, Math.min(items.length - 1, to));
    select(id(items[row]));
    reveal(row);
  };
  // From the row that was selected before Shift went down to this one, as the list has them.
  const reach = (to: number) => {
    if (!items.length) return;
    const row = Math.max(0, Math.min(items.length - 1, to));
    if (!several.size) start.current = selected;
    const from = find(items, start.current);
    if (from < 0 || from === row) return go(row); // one row, which is selected as one is
    select(id(items[row]), new Set(items.slice(Math.min(from, row), Math.max(from, row) + 1).map(id)));
    reveal(row);
  };
  // One row more, or one less. It is where Shift selects from then, also if it is out.
  const toggle = (row: number) => {
    const it = id(items[row]);
    const all = new Set(several.size ? several : at >= 0 ? [selected] : []);
    if (!all.delete(it)) all.add(it);
    start.current = it;
    if (all.size > 1) select(it, all);
    else select([...all][0] ?? "");
  };
  const everything = () => {
    if (items.length < 2) return go(0); // as above
    start.current = selected;
    select(selected, new Set(items.map(id)));
  };
  useImperativeHandle(handle, () => ({
    focus: () => box.current!.focus(),
    enter: () => {
      box.current!.focus();
      if (at < 0 && !several.size) go(0); // several rows can be selected without one that the keyboard is on
    },
  }));

  // The list changes when the user wants to see something else, and when more
  // of it arrives. That must not push away what they are looking at: somebody
  // about to click would click, and copy, something else.
  const before = useRef({ items, asked, selected, several, tall: view.height });
  useLayoutEffect(() => {
    const old = before.current;
    const coming = selected && at < 0;
    before.current = { items, asked, selected: coming ? old.selected : selected, several, tall: view.height };
    // Also if it was not selected here. The one that is left of several was selected already: turning to it would
    // move the list away under whoever has just taken the other row out, and is about to click the next one.
    if (at >= 0 && old.selected !== selected && !old.several.has(selected)) return reveal(at);
    if (old.asked !== asked) {
      pointed.current = "";
      if (at >= 0) return reveal(at);
      place.current = -1;
      return scroll(0);
    }
    const top = box.current!.scrollTop;
    // The bar for several rows takes its height from the list, and so does a window that gets smaller. The row
    // that the keyboard is on is not to end up behind that, if it was in sight.
    if (at >= 0 && view.height < old.tall && at * height >= top && (at + 2) * height <= top + old.tall) return reveal(at);
    if (old.items === items) return;
    const first = Math.floor(top / height);
    for (const it of [pointed.current, selected, first > 0 && old.items[first] ? id(old.items[first]) : ""]) {
      const from = find(old.items, it);
      const to = find(items, it);
      if (to >= 0 && from >= first && (from + 2) * height <= top + view.height) return scroll(top + (to - from) * height);
    }
  }, [items, asked, selected, view.height]);

  const keys = (e: KeyboardEvent) => {
    // The key for menus is about what is selected, as the arrows are.
    if (asks(e) && (several.size || at >= 0)) {
      e.preventDefault(); // the system would open its own
      return menu(several.size ? "" : selected, under(document.getElementById(`${rowId}${at}`) ?? box.current!));
    }
    // Only here, where no field has the keyboard: a field selects its own text with this.
    if ((mac ? e.metaKey : e.ctrlKey) && !e.altKey && !e.shiftKey && character(e.nativeEvent) === "a") {
      e.preventDefault(); // the browser would select all text in the window
      return everything();
    }
    const page = Math.max(1, Math.floor(view.height / height) - 2);
    const from = place.current;
    const to = { ArrowDown: from + 1, ArrowUp: from - 1, PageDown: from + page, PageUp: from - page, Home: 0, End: items.length - 1 }[e.key];
    if (to === undefined || e.metaKey || e.ctrlKey || e.altKey) return;
    e.preventDefault();
    (e.shiftKey ? reach : go)(to);
  };

  const first = Math.max(0, Math.floor(view.top / height) - spare);
  const last = Math.min(items.length, Math.ceil((view.top + view.height) / height) + spare);

  const room = view.width ? view.width - rest : Infinity;
  // A column that the user has sized is that wide wherever there is room for it, also while they drag its line.
  const line = useDragged(
    (to: { column: Column; width: number; shown?: Column[]; size?: Size }) => service.SetColumnWidth(to.column, to.width),
    (to) => to.column,
  );
  const sized: Partial<Record<Column, number>> = { ...app.settings.columnWidths, ...(line.dragged && { [line.dragged.column]: line.dragged.width }) };
  const span = (c: Column, size: Size) => sized[c] || all[c][size];
  const taken = (some: Column[], size: Size) => some.reduce((sum, c) => sum + span(c, size), 0);
  // The last ones go first, but not the one that says how the list is sorted.
  const wanted = [...columns].sort((a, b) => Number(b === order.by) - Number(a === order.by));
  const fitting = wanted.filter((_, i) => least + taken(wanted.slice(0, i + 1), "width") <= room);
  // More room could bring a column back, or make the others wider. While a line is dragged, that would take
  // it away from the pointer, so they stay as they are until it is let go.
  const shown = line.dragged?.shown ?? columns.filter((c) => fitting.includes(c));
  const size = line.dragged?.size ?? (enough + taken(shown, "wide") <= room ? "wide" : "width");
  const widths = { gridTemplateColumns: ["minmax(0, 1fr)", ...shown.map((c) => `${span(c, size)}px`), "42px"].join(" ") };
  const free = room - (size === "wide" ? enough : least) - taken(shown, size); // what the names can give to a column

  const head = (by: Order["by"], label: string, firstDown = false) => {
    const sortedBy = order.by === by;
    // The names take what the other columns leave, and those end at the right. So a line between two headings
    // moves with the left edge of the column on its right, and that is the column which it sizes.
    const next = shown[by === "name" ? 0 : shown.indexOf(by) + 1];
    return (
      <div key={by} role="columnheader" className={by} aria-label={label} aria-sort={sortedBy ? (order.down ? "descending" : "ascending") : "none"}>
        <button onClick={() => sort({ by, down: sortedBy ? !order.down : firstDown })}>
          {label}
          {sortedBy && <Icon.Chevron />}
        </button>
        {next && (
          <Edge
            key={next} // a column that drops out takes its line along, and the keyboard goes to the heading
            label={`Width of the ${all[next].label} column`}
            value={span(next, size)}
            min={all[next].least}
            max={Math.min(widest, span(next, size) + free)}
            left
            follow={(width) => line.follow(width === null ? null : { column: next, width, shown, size })}
            keep={(width) => line.keep({ column: next, width })}
          />
        )}
      </div>
    );
  };

  return (
    <div
      ref={box}
      className="table"
      role="grid"
      aria-label={`Contents of ${vault}`}
      aria-multiselectable="true"
      aria-rowcount={busy ? -1 : items.length + 1} // -1 means that nobody knows yet
      aria-activedescendant={at >= first && at < last ? `${rowId}${at}` : undefined}
      tabIndex={0}
      onScroll={({ currentTarget: t }) => setView({ top: t.scrollTop, height: t.clientHeight || view.height, width: t.clientWidth })}
      onKeyDown={keys}
    >
      <div role="row" className="row head" aria-rowindex={1} style={widths}>
        {head("name", "Name")}
        {shown.map((c) => head(c, all[c].label, c === "updated" || c === "created"))}
        <div role="columnheader" className="actions">
          <span className="unseen">Actions</span>
          <button aria-label="Choose columns" title="Choose columns" onClick={choose}>
            <Icon.Columns />
          </button>
        </div>
      </div>
      {!items.length && (
        <div role="row" className="nothing">
          <div role="gridcell" aria-colspan={shown.length + 2}>
            {children}
          </div>
        </div>
      )}
      <div className="rows" role="rowgroup" style={{ height: items.length * height }}>
        {items.slice(first, last).map((item, i) => {
          const row = first + i;
          return (
            <div
              key={id(item)}
              id={`${rowId}${row}`}
              role="row"
              className="row"
              aria-rowindex={row + 2}
              aria-selected={several.size ? several.has(id(item)) : row === at}
              data-active={row === at || undefined}
              style={{ ...widths, transform: `translateY(${row * height}px)` }}
              // On a Mac, Ctrl and a click are the other button of the mouse, which asks for the menu.
              onClick={(e) => (e.shiftKey ? reach(row) : (mac ? e.metaKey : e.ctrlKey) ? toggle(row) : go(row))}
              onContextMenu={(e) => {
                e.preventDefault();
                // On one of several selected rows it is about all of them.
                if (several.has(id(item))) return menu("", pointer(e));
                // As a click would, but not on the row that is selected already. That
                // would be turning to it anew, and its details may show another
                // version than the current one, which the menu is about then.
                if (several.size || row !== at) go(row);
                menu(id(item), pointer(e));
              }}
              onMouseEnter={() => (pointed.current = id(item))}
              onMouseLeave={() => (pointed.current = "")}
            >
              <div role="gridcell" className="name" title={item.name}>
                <Icon.KindIcon kind={item.kind} />
                <span>{item.name}</span>{" "}
                {!item.enabled && <span className="badge">Disabled</span>}
              </div>
              {shown.map((c) => {
                const { text, title, level } = cells[c](item);
                return (
                  <div key={c} role="gridcell" className="more" data-level={level} title={title || undefined}>
                    {text}
                  </div>
                );
              })}
              <div role="gridcell" className="actions">
                {item.kind === Kind.Secret && (
                  <button
                    className="quiet"
                    tabIndex={-1}
                    aria-label={`Copy ${item.name}`}
                    title="Copy value"
                    onClick={(e) => {
                      e.stopPropagation(); // copying does not select
                      app.copy({ vault, name: item.name });
                    }}
                  >
                    <Icon.Copy />
                  </button>
                )}
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}
