import { useMemo } from "react";
import { Kind, type Item } from "./api";
import { count, type Changing } from "./ChangeDialog";
import * as Icon from "./icons";

type Props = {
  items: Item[]; // the selected ones, as the list has them
  saving: boolean; // a file with secrets is on its way already
  copy: (names: string[]) => void;
  save: (names: string[]) => void;
  change: (how: Changing["how"], names: string[]) => void;
  clear: () => void;
};

/**
 * Selection is the bar about several selected items. What it does is for the
 * secrets among them that people look after: Azure itself looks after those
 * that belong to certificates.
 */
export function Selection({ items, saving, copy, save, change, clear }: Props) {
  const own = useMemo(() => items.filter((i) => i.kind === Kind.Secret && !i.managed), [items]);
  const names = useMemo(() => own.map((i) => i.name), [own]);
  const on = useMemo(() => own.filter((i) => i.enabled).length, [own]);
  const nobody = names.length ? "" : "This is for secrets that do not belong to a certificate. None is selected.";
  const all = (state: string) => (names.length === 1 ? `It is switched ${state} already.` : `They are all switched ${state} already.`);
  // why is what keeps a button from doing anything now, if something does. Go knows better what each
  // secret is like by now, so it gets all the names, and says which ones it has left as they are.
  const acts = [
    { label: "Copy to a vault…", why: nobody, run: () => copy(names) },
    { label: "Save to a file…", why: nobody || (saving ? "Strongroom is saving a file already." : ""), run: () => save(names) },
    { label: "Switch on", why: nobody || (on === names.length ? all("on") : ""), run: () => change("on", names) },
    { label: "Switch off", why: nobody || (on ? "" : all("off")), run: () => change("off", names) },
    { label: "Delete…", why: nobody, run: () => change("delete", names), danger: true },
  ];
  return (
    <div className="selection" role="toolbar" aria-label="Selected items">
      <button className="quiet" aria-label="Clear selection" title="Clear selection (Esc)" onClick={clear}>
        <Icon.Close />
      </button>
      <p>
        <b>{items.length.toLocaleString("en")} selected</b>
        {names.length < items.length && <span title="Keys, certificates and the secrets of certificates stay as they are."> The buttons are for {names.length ? count(names.length) : "none of them"}.</span>}
      </p>
      <div className="buttons">
        {acts.map(({ label, why, run, danger }) => (
          <button key={label} className={danger ? "delete" : undefined} aria-disabled={!!why} title={why || undefined} onClick={() => why || run()}>
            {label}
          </button>
        ))}
      </div>
    </div>
  );
}
