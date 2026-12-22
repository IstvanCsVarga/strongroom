import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type RefObject } from "react";
import type { Vault } from "./api";
import * as Icon from "./icons";

/** by is what the vaults are filtered by, in the order of the panel. Each tells what a vault has of it. */
const by = {
  Subscription: (v: Vault) => v.subscriptionId,
  // Two subscriptions can have one of the same name. To Azure it is the same name with other capitals.
  "Resource group": (v: Vault) => `${v.subscriptionId}/${v.resourceGroup.toLowerCase()}`,
  Region: (v: Vault) => v.location,
};
type By = keyof typeof by;

/** Choice is a line of the filter: a subscription, a resource group or a region. */
export type Choice = {
  by: By;
  id: string;
  name: string;
  /** vaults is how many of them have it. */
  vaults: number;
  /** of is one of those vaults. */
  of: Vault;
  /**
   * apart tells it from another one of its name: for a subscription the start of its ID, and for a resource
   * group the subscription that it is in.
   */
  apart?: string;
};

/** key tells a choice from all others, also from one of the same name in another group. */
export const key = (c: Choice) => `${c.by}/${c.id}`;

/** called is how a choice is named where nothing else is beside it. */
const called = (c: Choice) => (!c.apart ? c.name : c.by === "Subscription" ? `${c.name} ${c.apart}` : `${c.name} in ${c.apart}`);

/** twins gives each choice whose name another one has as well what tells the two apart. */
function twins(all: Choice[], apart: (c: Choice) => string) {
  // Counted first: to look at all the others for each one takes too long where there are thousands.
  const times = new Map<string, number>();
  for (const c of all) times.set(c.name.toLowerCase(), (times.get(c.name.toLowerCase()) ?? 0) + 1);
  return all.map((c) => (times.get(c.name.toLowerCase())! > 1 ? { ...c, apart: apart(c) } : c));
}

/**
 * lines are the choices of one kind that these vaults have, in the order of the list: by name, and subscriptions
 * without one last. Each is called as its first vault has it. A vault that has nothing of the kind adds no line:
 * nobody could tell what one without a word is for.
 */
function lines(kind: By, vaults: Vault[], name: (v: Vault) => string) {
  const found = new Map<string, Choice>();
  for (const v of vaults) {
    if (!name(v)) continue;
    const id = by[kind](v);
    const line = found.get(id) ?? { by: kind, id, name: name(v), vaults: 0, of: v };
    found.set(id, { ...line, vaults: line.vaults + 1 });
  }
  return [...found.values()].sort((a, b) => Number(a.id === a.name) - Number(b.id === b.name) || a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
}

/**
 * offer is what the filter has to choose from, and what of that is chosen. The
 * resource groups are those of the chosen subscriptions, or all of them if none
 * is chosen. A choice that is not on offer counts for nothing: nobody could take
 * it off, and no vault would fit it.
 */
export function offer(vaults: Vault[], chosen: string[]) {
  const on = (all: Choice[]) => all.filter((c) => chosen.includes(key(c)));
  // Azure lets two subscriptions have one name. A GUID is long, and its first part is enough to tell them apart.
  const subscriptions = twins(lines("Subscription", vaults, (v) => v.subscription), (c) => c.id.slice(0, 8));
  const theirs = on(subscriptions).map((c) => c.id);
  const groups = lines("Resource group", theirs.length ? vaults.filter((v) => theirs.includes(v.subscriptionId)) : vaults, (v) => v.resourceGroup);
  const within = (g: Choice) => called(subscriptions.find((c) => c.id === g.of.subscriptionId)!);
  const all = [...subscriptions, ...twins(groups, within), ...lines("Region", vaults, (v) => v.location)];
  return { all, on: on(all) };
}

/** fits says whether the filter shows a vault: it has any of what is chosen of each kind. */
export const fits = (v: Vault, on: Choice[]) =>
  (Object.keys(by) as By[]).every((kind) => {
    const these = on.filter((c) => c.by === kind);
    return !these.length || these.some((c) => c.id === by[kind](v));
  });

/** without takes a choice off. A subscription takes its resource groups along: they would be on offer again once no subscription is chosen. */
const without = (on: Choice[], c: Choice) => on.filter((other) => other !== c && !(c.by === "Subscription" && other.by === "Resource group" && other.of.subscriptionId === c.id));

type Props = {
  all: Choice[]; // what there is to choose from
  on: Choice[]; // what of it is chosen
  choose: (on: Choice[]) => void;
};

/** Filter is the button beside the field for the vaults, and the panel that it opens. */
export function Filter(props: Props) {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const label = `Filter the vaults${props.on.length ? `, ${props.on.length} chosen` : ""}`;
  return (
    <>
      <button ref={button} className="quiet filter" aria-label={label} title={label} aria-haspopup="dialog" aria-expanded={open} data-on={props.on.length > 0} onClick={() => setOpen(!open)}>
        <Icon.Funnel />
      </button>
      {open && <Panel {...props} button={button} close={() => setOpen(false)} />}
    </>
  );
}

/**
 * Panel has a checkbox for every choice. It is open until Escape, a click
 * elsewhere, or the keyboard going elsewhere closes it, and the list behind it
 * follows every change at once.
 */
function Panel({ all, on, choose, button, close }: Props & { button: RefObject<HTMLButtonElement | null>; close: () => void }) {
  const panel = useRef<HTMLDivElement>(null);
  const latest = useRef(close);
  latest.current = close;
  const boxes = () => [...panel.current!.querySelectorAll("input")];

  // It takes the keyboard, and gives it back to its button, unless that has gone elsewhere by then.
  useLayoutEffect(() => {
    const here = panel.current!;
    boxes()[0].focus();
    return () => {
      if (here.contains(document.activeElement) || document.activeElement === document.body) button.current?.focus();
    };
  }, []);
  useEffect(() => {
    const here = panel.current!;
    // Its button closes it by itself.
    const elsewhere = (e: Event) => here.contains(e.target as Node) || button.current?.contains(e.target as Node) || latest.current();
    // Not when the button of the mouse goes down: what is pressed then takes the keyboard afterwards, or takes
    // it away from everything, and the button of the filter would not keep it.
    document.addEventListener("click", elsewhere, true);
    document.addEventListener("contextmenu", elsewhere, true);
    // The field for the vaults takes the keyboard with its shortcut, and so does a vault or a dialog that opens.
    document.addEventListener("focusin", elsewhere, true);
    // Escape is for the panel wherever the keyboard is, also if it is on nothing. The panel would not hear the
    // key then, and the open vault would: it closes the details of an item with it.
    const escape = (e: globalThis.KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.stopPropagation();
      latest.current();
    };
    document.addEventListener("keydown", escape, true);
    return () => {
      document.removeEventListener("click", elsewhere, true);
      document.removeEventListener("contextmenu", elsewhere, true);
      document.removeEventListener("focusin", elsewhere, true);
      document.removeEventListener("keydown", escape, true);
    };
  }, []);

  const keys = (e: KeyboardEvent) => {
    if (e.key !== "Tab") return;
    // Tab goes around in the panel, and not on to what the panel covers. From the panel itself it goes inside.
    const first = boxes()[0];
    const last = boxes().at(-1)!;
    const [from, to] = e.shiftKey ? [first, last] : [last, first];
    if (e.target !== from && e.target !== panel.current) return;
    e.preventDefault();
    to.focus();
  };

  // A press on a word or a gap gives the keyboard to no checkbox, and on a Mac a press on a checkbox does not
  // either. The panel can hold it itself, so that Tab goes on inside, and takes it if a click has left it on nothing.
  return (
    <div
      ref={panel}
      className="filters"
      role="dialog"
      aria-label="Filter the vaults"
      tabIndex={-1}
      onKeyDown={keys}
      onClick={() => document.activeElement === document.body && panel.current!.focus()}
    >
      {(Object.keys(by) as By[]).map((kind) => (
        <fieldset key={kind}>
          <legend>{kind}</legend>
          <div>
            {all
              .filter((c) => c.by === kind)
              .map((c) => (
                <label key={c.id} title={c.by === "Subscription" ? `${c.name}, subscription ${c.id}` : called(c)}>
                  <input type="checkbox" checked={on.includes(c)} onChange={() => choose(on.includes(c) ? without(on, c) : [...on, c])} />
                  <bdi>{c.name}</bdi>{" "}
                  {c.apart && (
                    <>
                      <small>
                        <bdi>{c.apart}</bdi>
                      </small>{" "}
                    </>
                  )}
                  <small>
                    {c.vaults} <span className="unseen">{c.vaults === 1 ? "vault" : "vaults"}</span>
                  </small>
                </label>
              ))}
          </div>
        </fieldset>
      ))}
    </div>
  );
}

/** Chosen are the labels under the field for what the filter is set to. Each has a button that takes it off. */
export function Chosen({ on, choose }: Pick<Props, "on" | "choose">) {
  return (
    <div className="chosen" role="group" aria-label="Filter">
      {on.map((c) => (
        <span key={key(c)} title={called(c)}>
          <bdi>{c.name}</bdi>
          {c.apart && (
            <>
              {" "}
              <small>
                <bdi>{c.apart}</bdi>
              </small>
            </>
          )}
          <button className="quiet" aria-label={`Remove the filter ${called(c)}`} title={`Remove the filter ${called(c)}`} onClick={() => choose(without(on, c))}>
            <Icon.Close />
          </button>
        </span>
      ))}
      {on.length > 1 && <button onClick={() => choose([])}>Clear</button>}
    </div>
  );
}
