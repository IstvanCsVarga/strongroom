import { useContext, useEffect, useId, useRef, useState, type FormEvent } from "react";
import { Kind, Reason, service, tried, until, type Item, type Problem } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import { Field, Moment, reveal } from "./SecretDialog";
import { typed } from "./Sidebar";
import { roleFor, Trouble } from "./Trouble";

// What a new key of each kind can be used for. Go asks Azure for just that and says so in its question, and a test
// at the root holds that these two lists are Go's.
const uses = {
  RSA: ["encrypt", "decrypt", "sign", "verify", "wrapKey", "unwrapKey"],
  EC: ["sign", "verify"],
};
const sizes = [2048, 3072, 4096];
const curves = ["P-256", "P-384", "P-521"];

/** Came is what a reading of the vault has said about a key that Azure may have made: the key, if its list has one of that name. */
export type Came = { name: string; key?: Item };

/** outcome says that in a sentence. */
export const outcome = ({ name, key }: Came) => (key ? `The key ${key.name} was created.` : `The vault was read again, and it lists no key called ${name}.`);

type Props = {
  vault: string;
  /** doubts are the keys that Azure may have made, by the names that were asked for. Nobody knows until the vault has been read again. */
  doubts: string[];
  /** unread is why the list of keys could not be read since, if it could not. */
  unread?: Problem;
  /** came is what the last such reading has said about the keys that were in doubt then. */
  came: Came[];
  /** doubt says that Azure may have made a key, and has the vault read again. */
  doubt: (name: string) => void;
  /** made gets the key that Azure has made. */
  made: (key: Item) => void;
  /** refresh has the vault read again. */
  refresh: () => void;
  close: () => void;
};

/**
 * KeyDialog is where people choose what a new key is to be like. The page only says what they have chosen: Go
 * checks all of it, looks whether the name is free, and asks the user before it makes anything.
 */
export function KeyDialog({ vault, doubts, unread, came, doubt, made, refresh, close }: Props) {
  const { session } = useContext(AppContext);
  const [name, setName] = useState("");
  const [kind, setKind] = useState<keyof typeof uses>("RSA");
  const [size, setSize] = useState(sizes[0]);
  const [curve, setCurve] = useState(curves[0]);
  const [expires, setExpires] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [trouble, setTrouble] = useState<Problem | null>(null);
  const asking = useRef<AbortController>(null);
  const submit = useRef<HTMLButtonElement>(null);
  useEffect(() => () => asking.current?.abort(), []);
  useEffect(() => setTrouble(null), [session.connection]); // signing in may have solved it

  // After a try without a clear answer, nobody knows whether Azure has made the key. Only the vault can tell, once
  // it has been read again. Until then the key is not asked for again, by this dialog or by the next one: to Azure a
  // name is the same key in any capitals, whatever else is chosen for it. If the list has no such key then, it can
  // be asked for: Go looks once more before it makes one.
  const same = (one: string, other = name) => one.toLowerCase() === other.toLowerCase();
  const held = doubts.some((d) => same(d));
  const [asked, setAsked] = useState<{ name: string; absent?: boolean } | null>(null); // the key that got no clear answer here, and whether the list has none of its name
  const [said, say] = useState(""); // what has come of the keys in doubt that the alert is not about
  const heard = useRef(came);
  useEffect(() => {
    if (came === heard.current) return; // that was before this dialog
    heard.current = came;
    // The key whose name is in the field is the one that was made, whichever dialog has asked for it.
    const mine = came.find((c) => same(c.name));
    if (mine?.key) {
      made(mine.key);
      return close();
    }
    // What the alert has said is over. Whoever has typed something else since goes on with that. While a dialog is
    // open, a screen reader hears nothing from the vault behind it, so the dialog says what has come of the rest.
    const its = trouble && asked ? came.find((c) => same(c.name, asked.name)) : undefined;
    if (its?.key) setTrouble(null);
    else if (its) setAsked({ name: its.name, absent: true });
    say(came.filter((c) => c.key || c !== its).map(outcome).join(" "));
  }, [came]);

  // An alert that goes away takes its buttons along, and with them the keyboard if one of them had it. A dialog does
  // not get it back by itself.
  useEffect(() => {
    if (document.activeElement === document.body) submit.current!.focus();
  }, [!!trouble, !!unread]);

  const create = (e: FormEvent) => {
    e.preventDefault();
    if (busy || held) return;
    submit.current!.focus(); // the fields are about to let go of the keyboard
    setBusy(true);
    setTrouble(null);
    setAsked(null);
    say("");
    const stop = (asking.current = new AbortController());
    // Go refuses a key that has both a size and a curve, so what was chosen for the other kind stays here.
    const spec = { name, kind, size: kind === "RSA" ? size : 0, curve: kind === "EC" ? curve : "", expires: expires ? new Date(expires).toISOString() : null };
    until(stop.signal, service.CreateKey(vault, spec)).then(
      (key) => {
        setBusy(false);
        if (!key) return; // the user has said no
        made(key);
        close();
      },
      (e) => {
        if (stop.signal.aborted) return;
        setBusy(false);
        const why = tried(e);
        setTrouble(why);
        if (why.reason !== Reason.Unsure) return;
        setAsked({ name });
        doubt(name);
      },
    );
  };
  const cancel = () => {
    if (busy) doubt(name); // it may be too late
    close();
  };

  return (
    <Dialog title={`New key in ${vault}`} close={cancel} stay={busy}>
      {/* A key that is held down presses again and again, and after a quick no the next press would ask once more. */}
      <form onSubmit={create} onKeyDown={(e) => e.key === "Enter" && e.repeat && e.preventDefault()}>
        <fieldset disabled={busy}>
          <Field label="Name">
            {(field) => <input {...field} {...typed} required pattern="[0-9A-Za-z\-]{1,127}" title="Letters, digits and hyphens" value={name} onChange={(e) => setName(e.target.value)} />}
          </Field>
          <Choice label="Kind" options={["RSA", "EC"]} text={(kind) => (kind === "EC" ? "Elliptic curve" : kind)} value={kind} set={setKind} hint={`It can be used for: ${uses[kind].join(", ")}.`} />
          {kind === "RSA" ? <Choice label="Size" options={sizes} text={(bits) => `${bits} bits`} value={size} set={setSize} /> : <Choice label="Curve" options={curves} value={curve} set={setCurve} />}
          <div className="checks">
            <Moment label="Expires" value={expires} set={setExpires} />
          </div>
        </fieldset>
        {trouble && (
          <div ref={reveal}>
            <Trouble
              problem={trouble}
              vault={vault}
              change="make"
              kind={Kind.Key}
              says={asked?.absent ? { title: "The list has no such key", text: `The vault was read again, and it lists no key called ${asked.name}. You can try again: Strongroom looks first whether the name is still free.` } : undefined}
            />
          </div>
        )}
        {unread && (
          <div ref={reveal}>
            <Trouble problem={unread} vault={vault} role={roleFor(Kind.Key)} retry={refresh} />
          </div>
        )}
        <div className="buttons">
          {/* Where "Create" does nothing, something says why. An alert that has said so can be gone by then: signing in again takes it away, and another dialog has never had it. */}
          <p role="status">{busy ? "Asking Azure…" : !held ? said : unread ? "The vault could not be read, so nobody knows whether it has this key." : "Reading the vault again, to see whether it has this key…"}</p>
          <button type="button" onClick={cancel}>
            Cancel
          </button>
          <button ref={submit} className="primary" aria-disabled={busy || held}>
            Create
          </button>
        </div>
      </form>
    </Dialog>
  );
}

type ChoiceProps<T> = { label: string; options: T[]; text?: (option: T) => string; value: T; set: (value: T) => void; hint?: string };

/** Choice is one of a few, side by side. */
function Choice<T extends string | number>({ label, options, text = String, value, set, hint }: ChoiceProps<T>) {
  const id = useId();
  return (
    <fieldset role="radiogroup" aria-labelledby={id} aria-describedby={hint && `${id}hint`}>
      <legend id={id}>{label}</legend>
      <div className="segments">
        {options.map((option) => (
          <label key={option}>
            <input type="radio" name={id} checked={value === option} onChange={() => set(option)} />
            <span>{text(option)}</span>
          </label>
        ))}
      </div>
      {hint && (
        <p id={`${id}hint`} className="hint">
          {hint}
        </p>
      )}
    </fieldset>
  );
}
