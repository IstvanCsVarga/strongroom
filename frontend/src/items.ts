import { useCallback, useEffect, useRef, useState } from "react";
import { Kind, problem, service, until, type Item, type Problem } from "./api";

export const kinds = [Kind.Secret, Kind.Key, Kind.Certificate];
export const plural = { [Kind.$zero]: "All", [Kind.Secret]: "Secrets", [Kind.Key]: "Keys", [Kind.Certificate]: "Certificates" };

/** An item's name is only unique within its kind. Go's searches return this, too. */
export const id = (i: Pick<Item, "kind" | "name">) => `${i.kind}/${i.name}`;

/** read is the reading of the vault that a list is from, as useItems names it. A list that is still busy has none. */
export type List = { items: Item[]; problem?: Problem; busy: boolean; read?: string };

/**
 * useList reads all pages of a vault's secrets, keys or certificates, and again
 * when again changes. Until there is a complete list, every page shows up as
 * soon as it arrives. After that, the old list stays until the new one is
 * complete. Nothing goes away before.
 */
function useList(vault: string, kind: Kind, again: string) {
  const [list, setList] = useState<List>({ items: [], busy: true });
  const whole = useRef(false); // whether list is a complete one
  useEffect(() => {
    const stop = new AbortController();
    const show = (l: List) => {
      if (stop.signal.aborted) return;
      if (!l.busy) whole.current = !l.problem;
      const arrived = new Set(l.items.map((i) => i.name));
      setList((old) => {
        if (!l.busy) return { ...l, read: again };
        return { items: whole.current ? old.items : [...l.items, ...old.items.filter((i) => !arrived.has(i.name))], busy: true };
      });
    };
    const read = async () => {
      let items: Item[] = [];
      show({ items, busy: true });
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
  }, [vault, kind, again]);
  return [list, setList] as const;
}

/**
 * useItems reads everything in a vault. Each kind can fail on its own. Whatever
 * else is about the vault is out of date when again changes.
 */
export function useItems(vault: string, connection: number) {
  const [tries, setTries] = useState(0);
  const again = `${connection} ${tries}`;
  const [secrets, setSecrets] = useList(vault, Kind.Secret, again);
  const [keys, setKeys] = useList(vault, Kind.Key, again);
  const [certificates, setCertificates] = useList(vault, Kind.Certificate, again);
  const lists: Record<string, List> = { [Kind.Secret]: secrets, [Kind.Key]: keys, [Kind.Certificate]: certificates };
  const set: Record<string, typeof setSecrets> = { [Kind.Secret]: setSecrets, [Kind.Key]: setKeys, [Kind.Certificate]: setCertificates };
  const refresh = useCallback(() => setTries((n) => n + 1), []);
  return {
    lists,
    again,
    refresh,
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
/** columns are what a list can show besides the names, and how wide each one is where there is little room, and where there is more. */
export const columns = {
  expires: { label: "Expires", width: 160, wide: 200, compare: (a, b) => time(a.expires) - time(b.expires) },
  updated: { label: "Updated", width: 116, wide: 116, compare: (a, b) => time(a.updated) - time(b.updated) },
  created: { label: "Created", width: 116, wide: 116, compare: (a, b) => time(a.created) - time(b.created) },
  type: { label: "Content type", width: 120, wide: 160, compare: (a, b) => text(a.contentType, b.contentType) },
  tags: { label: "Tags", width: 140, wide: 240, compare: (a, b) => text(tagged(a), tagged(b)) },
} satisfies Record<string, { label: string; width: number; wide: number; compare: Compare }>;

export type Column = keyof typeof columns;
export type Order = { by: Column | "name"; down: boolean };

export function sorted(items: Item[], { by, down }: Order): Item[] {
  const first: Compare = by === "name" ? () => 0 : columns[by].compare;
  const compare: Compare = (a, b) => first(a, b) || byName(a.name, b.name);
  return [...items].sort((a, b) => (down ? compare(b, a) : compare(a, b)));
}
