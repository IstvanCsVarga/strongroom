import { useCallback, useEffect, useRef, useState } from "react";
import { Kind, problem, Reason, service, until, type Item, type Problem } from "./api";

export const kinds = [Kind.Secret, Kind.Key, Kind.Certificate];
export const plural = { [Kind.$zero]: "All", [Kind.Secret]: "Secrets", [Kind.Key]: "Keys", [Kind.Certificate]: "Certificates" };
/** named names kinds within a sentence. */
export const named = (these: Kind[]) => these.map((k) => plural[k].toLowerCase()).join(" and ");

/** An item's name is only unique within its kind. Go's searches return this, too. */
export const id = (i: Pick<Item, "kind" | "name">) => `${i.kind}/${i.name}`;

/**
 * List is what there is of a kind. While it is only checked whether Azure answers otherwise by now, it is not busy.
 * read is the reading of the vault that a list is from, as useItems names it. A list that is still busy has none.
 * whole says that the items are a complete list, also while the vault is read again and the list from before stays.
 */
export type List = { items: Item[]; problem?: Problem; busy: boolean; checking?: boolean; read?: string; whole?: boolean };

/** unanswered tells a problem that is no answer of Azure's about the vault: the network was away, Azure was busy, or something else answered for it. */
export const unanswered = (p: Problem) => [Reason.Unreachable, Reason.Throttled, Reason.Intercepted].includes(p.reason);

/**
 * useList reads all pages of a vault's secrets, keys or certificates, and again
 * when again changes. Until there is a complete list, every page shows up as
 * soon as it arrives. After that, the old list stays until the new one is
 * complete. Nothing goes away before.
 *
 * It also reads them again when checks changes. That is only a look at whether
 * Azure answers otherwise by now, so what the list says stays until it does:
 * also a refusal. A look does not make the list busy. One that Azure has not
 * answered changes nothing: it says no more than was known before.
 */
function useList(vault: string, kind: Kind, again: string, checks: number) {
  const [list, setList] = useState<List>({ items: [], busy: true });
  const whole = useRef(false); // whether list is a complete one
  const last = useRef(""); // what it was read for last
  useEffect(() => {
    const look = last.current === `${vault} ${again}`;
    last.current = `${vault} ${again}`;
    const stop = new AbortController();
    const show = (l: List) => {
      if (stop.signal.aborted) return;
      if (look && l.problem && unanswered(l.problem)) return setList((old) => ({ ...old, checking: false }));
      if (!l.busy) whole.current = !l.problem;
      const arrived = new Set(l.items.map((i) => i.name));
      setList((old) => {
        if (!l.busy) return { ...l, read: again, whole: whole.current };
        if (look && whole.current) return old; // a page of a list that is complete as it is
        return { items: whole.current ? old.items : [...l.items, ...old.items.filter((i) => !arrived.has(i.name))], busy: true, whole: whole.current };
      });
    };
    const read = async () => {
      let items: Item[] = [];
      if (look) setList((old) => ({ ...old, checking: true }));
      else show({ items, busy: true });
      try {
        let next = "";
        do {
          const page = await until(stop.signal, service.Items(vault, kind, next));
          items = items.concat(page.items ?? []);
          next = page.next;
          show({ items, busy: next !== "" });
        } while (next);
      } catch (e) {
        show({ items, problem: problem(e), busy: false });
      }
    };
    void read();
    return () => stop.abort();
  }, [vault, kind, again, checks]);
  return [list, setList] as const;
}

/**
 * useItems reads everything in a vault. Each kind can fail on its own. Whatever
 * else is about the vault is out of date when again changes. To check some
 * kinds reads those once more and leaves again as it is: that is for a vault
 * that waits for Azure to let the user in, where nothing else has changed.
 */
export function useItems(vault: string, connection: number) {
  const [tries, setTries] = useState(0);
  const [checks, setChecks] = useState<Record<string, number>>({}); // of each kind
  const again = `${connection} ${tries}`;
  const [secrets, setSecrets] = useList(vault, Kind.Secret, again, checks[Kind.Secret] ?? 0);
  const [keys, setKeys] = useList(vault, Kind.Key, again, checks[Kind.Key] ?? 0);
  const [certificates, setCertificates] = useList(vault, Kind.Certificate, again, checks[Kind.Certificate] ?? 0);
  const lists: Record<string, List> = { [Kind.Secret]: secrets, [Kind.Key]: keys, [Kind.Certificate]: certificates };
  const set: Record<string, typeof setSecrets> = { [Kind.Secret]: setSecrets, [Kind.Key]: setKeys, [Kind.Certificate]: setCertificates };
  const refresh = useCallback(() => setTries((n) => n + 1), []);
  const check = useCallback((these: Kind[]) => setChecks((old) => ({ ...old, ...Object.fromEntries(these.map((k) => [k, (old[k] ?? 0) + 1])) })), []);
  return {
    lists,
    again,
    refresh,
    check,
    /** looks says how often a kind was checked. Whatever else is about that kind may answer otherwise since. */
    looks: (kind: Kind) => checks[kind] ?? 0,
    /**
     * changed shows a secret or a key as Azure has just saved it, if that is known, and reads everything again.
     * Azure takes a name in any capitals, so it can answer in other ones than the list has. It is the item of the
     * list all the same, and keeps the name that the list has for it until the vault has been read.
     */
    changed: (item?: Item) => {
      const same = (i: Item) => i.name.toLowerCase() === item!.name.toLowerCase();
      if (item) set[item.kind]((old) => ({ ...old, items: [...old.items.filter((i) => !same(i)), { ...item, name: old.items.find(same)?.name ?? item.name }] }));
      refresh();
    },
    /** removed takes out of the lists what Azure has just deleted, and reads everything again. */
    removed: (names: string[], kind = Kind.Secret) => {
      // Azure deletes the key and the secret of a certificate with it. Their lists can come later than its own.
      for (const its of kind === Kind.Certificate ? kinds : [kind]) set[its]((old) => ({ ...old, items: old.items.filter((i) => !names.includes(i.name)) }));
      refresh();
    },
  };
}

/** together leaves out the secret and the key that Azure keeps for each certificate. */
export function together(lists: Record<string, List>): Item[] {
  const certificates = lists[Kind.Certificate];
  const names = new Set(certificates.items.map((i) => i.name));
  return kinds.flatMap((k) => lists[k].items).filter((i) => !i.managed || !(certificates.busy || names.has(i.name)));
}

const byName = new Intl.Collator("en", { numeric: true, sensitivity: "base" }).compare;
const time = (t: string | null) => (t ? Date.parse(t) : Infinity);

/** text puts what is empty last. */
const text = (a: string, b: string) => Number(!a) - Number(!b) || byName(a, b);
export const tagged = (i: Item) => Object.entries(i.tags ?? {}).map(([name, value]) => `${name}: ${value}`).join(", ");

type Compare = (a: Item, b: Item) => number;
/**
 * columns are what a list can show besides the names, and how wide each one is where there is little room, and
 * where there is more. The user can make it as narrow as its heading still reads, which is what Go has as well.
 */
export const columns = {
  expires: { label: "Expires", width: 160, wide: 200, least: 80, compare: (a, b) => time(a.expires) - time(b.expires) },
  updated: { label: "Updated", width: 116, wide: 116, least: 88, compare: (a, b) => time(a.updated) - time(b.updated) },
  created: { label: "Created", width: 116, wide: 116, least: 88, compare: (a, b) => time(a.created) - time(b.created) },
  type: { label: "Content type", width: 120, wide: 160, least: 116, compare: (a, b) => text(a.contentType, b.contentType) },
  tags: { label: "Tags", width: 140, wide: 240, least: 64, compare: (a, b) => text(tagged(a), tagged(b)) },
} satisfies Record<string, { label: string; width: number; wide: number; least: number; compare: Compare }>;

export type Column = keyof typeof columns;
export type Order = { by: Column | "name"; down: boolean };

export function sorted(items: Item[], { by, down }: Order): Item[] {
  const first: Compare = by === "name" ? () => 0 : columns[by].compare;
  const compare: Compare = (a, b) => first(a, b) || byName(a.name, b.name);
  return [...items].sort((a, b) => (down ? compare(b, a) : compare(a, b)));
}
