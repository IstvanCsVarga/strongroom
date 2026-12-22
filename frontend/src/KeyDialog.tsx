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
export const sizes = [2048, 3072, 4096];
export const curves = ["P-256", "P-384", "P-521"];

/** Doubt is a key or a certificate that Azure may have made, by the name that was asked for. One from a file was imported, if it is there. */
export type Doubt = { kind: Kind; name: string; imported?: boolean };

/** Came is what a reading of the vault has said about one of them: the thing, if its list has one of that name. */
export type Came = Doubt & { item?: Item };

/** outcome says that in a sentence. Azure takes a while to make a certificate, and lists it when it is done. */
export const outcome = ({ kind, name, imported, item }: Came) =>
  item
    ? `The ${kind} ${item.name} was ${imported ? "imported" : "created"}.`
    : `The vault was read again, and it lists no ${kind} called ${name}.${kind === Kind.Certificate && !imported ? " Azure may still be making it: look again in a while." : ""}`;

/** Doubts is what a dialog that makes something hears from its vault about what Azure may have made, and what it tells the vault. */
export type Doubts = {
  /** doubts are the keys and certificates that Azure may have made. Nobody knows until the vault has been read again. */
  doubts: Doubt[];
  /** unread is why the list of what the dialog makes could not be read since, if it could not. */
  unread?: Problem;
  /** came is what the last such reading has said about those that were in doubt then. */
  came: Came[];
  /** doubt says that Azure may have made something, and has the vault read again. */
  doubt: (of: Doubt) => void;
  /** made gets what Azure has made, and what the vault says of it if that is not that it was created. */
  made: (item: Item, says?: string) => void;
  /** refresh has the vault read again. */
  refresh: () => void;
  close: () => void;
};

/**
 * useDoubt is what a dialog does about the thing in its name field while Azure may have made it. After a try without
 * a clear answer, nobody knows whether Azure has. Only the vault can tell, once it has been read again. Until then
 * the thing is not asked for again, by this dialog or by the next one: to Azure a name is the same key, or the same
 * certificate, in any capitals, whatever else is chosen for it. If the list has no such thing then, it can be asked
 * for: Go looks once more before it makes one.
 *
 * trouble says whether the dialog shows what went wrong with its last try, and settle takes that away.
 */
export function useDoubt(of: Doubt, { doubts, unread, came, doubt, made, close }: Doubts, trouble: boolean, settle: () => void) {
  const same = (c: Doubt, name = of.name) => c.kind === of.kind && c.name.toLowerCase() === name.toLowerCase();
  const held = doubts.some((d) => same(d));
  const [asked, setAsked] = useState<{ name: string; absent?: Came } | null>(null); // what got no clear answer here, and what the vault has said if its list has none of that name
  const [said, say] = useState(""); // what has come of the things in doubt that the alert is not about
  const heard = useRef(came);
  useEffect(() => {
    if (came === heard.current) return; // that was before this dialog
    heard.current = came;
    // The thing whose name is in the field is the one that was made, whichever dialog has asked for it.
    const mine = came.find((c) => same(c));
    if (mine?.item) {
      made(mine.item, outcome(mine));
      return close();
    }
    // What the alert has said is over. Whoever has typed something else since goes on with that. While a dialog is
    // open, a screen reader hears nothing from the vault behind it, so the dialog says what has come of the rest.
    const its = trouble && asked ? came.find((c) => same(c, asked.name)) : undefined;
    if (its?.item) settle();
    else if (its) setAsked({ name: its.name, absent: its });
    say(came.filter((c) => c.item || c !== its).map(outcome).join(" "));
  }, [came]);
  return {
    /** held says that the thing is in doubt, so it is not asked for. */
    held,
    /** says is what the alert about the last try means once the list has no such thing. */
    says: asked?.absent && { title: `The list has no such ${of.kind}`, text: `${outcome(asked.absent)} You can try again: Strongroom looks first whether the name is still free.` },
    /** line is what the dialog says while it does nothing else. Where its button does nothing, that is why. An alert that has said so can be gone by then: signing in again takes it away, and another dialog has never had it. */
    line: !held ? said : unread ? `The vault could not be read, so nobody knows whether it has this ${of.kind}.` : `Reading the vault again, to see whether it has this ${of.kind}…`,
    /** begin is for a new try: what was said about the last one is over. */
    begin: () => {
      setAsked(null);
      say("");
    },
    /** unanswered is for a try that got no clear answer. */
    unanswered: () => {
      setAsked({ name: of.name });
      doubt(of);
    },
  };
}

type Props = Doubts & { vault: string };

/**
 * KeyDialog is where people choose what a new key is to be like. The page only says what they have chosen: Go
 * checks all of it, looks whether the name is free, and asks the user before it makes anything.
 */
export function KeyDialog(props: Props) {
  const { vault, unread, doubt, made, refresh, close } = props;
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
  const doubtful = useDoubt({ kind: Kind.Key, name }, props, !!trouble, () => setTrouble(null));

  // An alert that goes away takes its buttons along, and with them the keyboard if one of them had it. A dialog does
  // not get it back by itself.
  useEffect(() => {
    if (document.activeElement === document.body) submit.current!.focus();
  }, [!!trouble, !!unread]);

  const create = (e: FormEvent) => {
    e.preventDefault();
    if (busy || doubtful.held) return;
    submit.current!.focus(); // the fields are about to let go of the keyboard
    setBusy(true);
    setTrouble(null);
    doubtful.begin();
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
        if (why.reason === Reason.Unsure) doubtful.unanswered();
      },
    );
  };
  const cancel = () => {
    if (busy) doubt({ kind: Kind.Key, name }); // it may be too late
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
            <Trouble problem={trouble} vault={vault} change="make" kind={Kind.Key} says={doubtful.says} />
          </div>
        )}
        {unread && (
          <div ref={reveal}>
            <Trouble problem={unread} vault={vault} role={roleFor(Kind.Key)} retry={refresh} />
          </div>
        )}
        <div className="buttons">
          <p role="status">{busy ? "Asking Azure…" : doubtful.line}</p>
          <button type="button" onClick={cancel}>
            Cancel
          </button>
          <button ref={submit} className="primary" aria-disabled={busy || doubtful.held}>
            Create
          </button>
        </div>
      </form>
    </Dialog>
  );
}

type ChoiceProps<T> = { label: string; options: T[]; text?: (option: T) => string; value: T; set: (value: T) => void; hint?: string };

/** Choice is one of a few, side by side. */
export function Choice<T extends string | number>({ label, options, text = String, value, set, hint }: ChoiceProps<T>) {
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
