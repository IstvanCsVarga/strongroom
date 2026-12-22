import { useContext, useMemo } from "react";
import { Kind, type Item } from "./api";
import { count, type Changing } from "./ChangeDialog";
import { AppContext, noFiles } from "./context";
import * as Icon from "./icons";
import { Menu, type At } from "./Menu";

type Props = {
  items: Item[]; // the selected ones, as the list has them
  saving: boolean; // a file with secrets is on its way already
  copy: (names: string[]) => void;
  save: (names: string[]) => void;
  change: (how: Changing["how"], names: string[]) => void;
  clear: () => void;
  /** menu is there while a right click on one of them, or the key for menus, has asked for theirs. */
  menu?: { at: At; close: () => void };
};

/**
 * Selection is the bar about several selected items, and their menu. What they
 * do is for the secrets among them that people look after: Azure itself looks
 * after those that belong to certificates.
 */
export function Selection({ items, saving, copy, save, change, clear, menu }: Props) {
  const own = useMemo(() => items.filter((i) => i.kind === Kind.Secret && !i.managed), [items]);
  const names = useMemo(() => own.map((i) => i.name), [own]);
  const on = useMemo(() => own.filter((i) => i.enabled).length, [own]);
  const selected = `${items.length.toLocaleString("en")} selected`;
  const secrets = count(names.length);
  const nobody = names.length ? "" : "This is for secrets that do not belong to a certificate. None is selected.";
  const forbidden = noFiles(useContext(AppContext));
  const all = (state: string) => (names.length === 1 ? `It is switched ${state} already.` : `They are all switched ${state} already.`);
  // why is what keeps a button from doing anything now, if something does. Go knows better what each
  // secret is like by now, so it gets all the names, and says which ones it has left as they are.
  // The menu is away from the bar, so there each one says how many secrets it is for.
  const acts = [
    { label: "Copy to a vault…", entry: `Copy ${secrets} to a vault…`, why: nobody, run: () => copy(names) },
    { label: "Save to a file…", entry: `Save ${secrets} to a file…`, why: forbidden || nobody || (saving ? "Strongroom is saving a file already." : ""), run: () => save(names) },
    { label: "Switch on", entry: `Switch on ${secrets}`, why: nobody || (on === names.length ? all("on") : ""), run: () => change("on", names) },
    { label: "Switch off", entry: `Switch off ${secrets}`, why: nobody || (on ? "" : all("off")), run: () => change("off", names) },
    { label: "Delete…", entry: `Delete ${secrets}…`, why: nobody, run: () => change("delete", names), danger: true },
  ];
  // A right click offers what the buttons do: the same functions, in the same states. Without a secret that they are for, it has none of them.
  const [toVault, toFile, switchOn, switchOff, remove] = names.length ? acts.map(({ entry, why, run, danger }) => ({ label: entry, off: !!why, why: why || undefined, run, danger })) : [];
  return (
    <div className="selection" role="group" aria-label="Selected items">
      {menu && <Menu label={selected} at={menu.at} entries={[[toVault, toFile], [switchOn, switchOff], [remove], [{ label: "Clear selection", run: clear }]]} close={menu.close} />}
      <button className="quiet" aria-label="Clear selection" title="Clear selection (Esc)" onClick={clear}>
        <Icon.Close />
      </button>
      <p>
        <b>{selected}</b>
        {names.length < items.length && <span title="Keys, certificates and the secrets of certificates stay as they are."> The buttons are for {names.length ? secrets : "none of them"}.</span>}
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
