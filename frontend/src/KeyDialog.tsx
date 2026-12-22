import { useContext, useEffect, useId, useRef, useState, type FormEvent } from "react";
import { Kind, problem, service, until, type Item, type Problem } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import { Field, Moment, reveal } from "./SecretDialog";
import { typed } from "./Sidebar";
import { Trouble } from "./Trouble";

// What a new key of each kind can be used for. Go asks Azure for just that and says so in its question, and a test
// at the root holds that these two lists are Go's.
const uses = {
  RSA: ["encrypt", "decrypt", "sign", "verify", "wrapKey", "unwrapKey"],
  EC: ["sign", "verify"],
};
const sizes = [2048, 3072, 4096];
const curves = ["P-256", "P-384", "P-521"];

type Props = {
  vault: string;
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
export function KeyDialog({ vault, made, refresh, close }: Props) {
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

  const create = (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    submit.current!.focus(); // the fields are about to let go of the keyboard
    setBusy(true);
    setTrouble(null);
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
        setTrouble(problem(e));
      },
    );
  };
  const cancel = () => {
    if (busy) refresh(); // it may be too late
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
            <Trouble problem={trouble} vault={vault} change="make" kind={Kind.Key} />
          </div>
        )}
        <div className="buttons">
          <p role="status">{busy && "Asking Azure…"}</p>
          <button type="button" onClick={cancel}>
            Cancel
          </button>
          <button ref={submit} className="primary" aria-disabled={busy}>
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
