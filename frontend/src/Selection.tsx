import { useMemo } from "react";
import { Kind, type Item } from "./api";
import * as Icon from "./icons";

type Props = {
  items: Item[]; // the selected ones, as the list has them
  saving: boolean; // a file with secrets is on its way already
  copy: (names: string[]) => void;
  save: (names: string[]) => void;
  clear: () => void;
};

/**
 * Selection is the bar about several selected items. What it does is for the
 * secrets among them that people look after: Azure itself looks after those
 * that belong to certificates.
 */
export function Selection({ items, saving, copy, save, clear }: Props) {
  const names = useMemo(() => items.filter((i) => i.kind === Kind.Secret && !i.managed).map((i) => i.name), [items]);
  const secrets = names.length === 1 ? "1 secret" : `${names.length.toLocaleString("en")} secrets`;
  const nobody = names.length ? "" : "This is for secrets that do not belong to a certificate. None is selected.";
  // why is what keeps a button from doing anything now, if something does.
  const acts = [
    { label: "Copy to a vault…", why: nobody, run: () => copy(names) },
    { label: "Save to a file…", why: nobody || (saving ? "Strongroom is saving a file already." : ""), run: () => save(names) },
  ];
  return (
    <div className="selection" role="toolbar" aria-label="Selected items">
      <button className="quiet" aria-label="Clear selection" title="Clear selection (Esc)" onClick={clear}>
        <Icon.Close />
      </button>
      <p>
        <b>{items.length.toLocaleString("en")} selected</b>
        {names.length < items.length && <span title="Keys, certificates and the secrets of certificates stay as they are."> The buttons are for {names.length ? secrets : "none of them"}.</span>}
      </p>
      <div className="buttons">
        {acts.map(({ label, why, run }) => (
          <button key={label} aria-disabled={!!why} title={why || undefined} onClick={() => why || run()}>
            {label}
          </button>
        ))}
      </div>
    </div>
  );
}
