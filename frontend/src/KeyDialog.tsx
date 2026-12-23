import { useContext, useEffect, useId, useRef, useState, type FormEvent } from "react";
import { Kind, problem, Reason, service, tried, until, type Item, type Problem } from "./api";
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

/**
 * Doubt is a key or a certificate that Azure may have made, by the name that was asked for. One from a file was
 * imported, if it is there. had tells whether the vault's list had one of that name when it was asked for, if there
 * was a whole list then: what the vault had before is not what was made. That list can be hours old, so one without
 * the name does not tell that the name was free. sent says that Go has sent the thing, which it does only under a
 * name that it has found free a moment before: Go says itself then that there was no clear answer. Whoever gives up
 * while Go is asked does not hear whether Go has sent anything, and what comes back without a word of Go's does not
 * tell either. until is until when a list of the vault can tell that a thing in it is the one that Go has sent, by
 * this computer's clock: for a short while after the thing was asked for. Later, somebody else may have made one of
 * that name. That time is over at once when a reading of the vault fails or the vault's tab is closed, because
 * nobody knows when the next reading will be.
 */
export type Doubt = { kind: Kind; name: string; imported?: boolean; had?: boolean; sent?: boolean; until?: number };

/**
 * short is how long a try and the reading after it may take together for that reading to tell that a thing is the
 * one that was sent. Go gives its look at the name and its request two minutes each, and the user answers in
 * between. Go's clock stands still while the computer sleeps, so its moment can be hours, and so can a reading.
 */
const short = 300_000;

/** Came is what a reading of the vault has said about one of them: the thing, if its list has one of that name, and whether the reading was too late to tell whose that is. */
export type Came = Doubt & { item?: Item; late?: boolean };

/**
 * ours tells whether what a reading has said is that the thing was made: the list has it, the list before did not,
 * Go has sent it under a name that it had found free, and the reading was in time. The clock is asked for nothing
 * else: when the thing was made is Azure's time against this computer's, and a thing that is newer than the try is
 * still somebody else's if nothing was sent.
 */
export const ours = (c: Came) => !!c.item && c.had === false && !!c.sent && !c.late;

/**
 * already tells whether the thing that a reading has found is one that the vault had before: its list had the
 * name, and Go has not found the name free since. Where Go has, the one that the list had was gone by then.
 */
const already = (c: Came) => !!c.had && !c.sent;

/**
 * outcome says that in a sentence. Azure takes a while to make a certificate, and lists it when it is done. One that
 * the vault had before is told as that. Without a list from before nobody can tell, and neither where the list did
 * not have the thing and the window has not heard that Go has sent it, or the reading was too late, or where the
 * list had one that Go has found gone: somebody else may have made it since.
 */
export const outcome = (c: Came) => {
  const { kind, name, imported, had, item } = c;
  if (!item) return `The vault was read again, and it lists no ${kind} called ${name}.${kind === Kind.Certificate && !imported ? " Azure may still be making it: look again in a while." : ""}`;
  if (ours(c)) return `The ${kind} ${item.name} was ${imported ? "imported" : "created"}.`;
  const has = `The vault was read again. It has a ${kind} called ${item.name}`;
  if (already(c)) return `${has}, and it had one of that name before.`;
  return `${has}. Strongroom cannot tell whether that is the one that was asked for, because ${had === undefined ? `it had no list of the vault's ${kind}s before` : "somebody else may have made it since the vault was read before"}.`;
};

/** unsettled tells whether that sentence leaves open what has come of the thing: Azure may still be making it, or nobody can tell whose it is. */
export const unsettled = (c: Came) => (c.item ? !ours(c) && !already(c) : c.kind === Kind.Certificate && !c.imported);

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
  /** has tells whether the vault's list has a thing of that kind and name. Without a whole list it can only tell that it has. */
  has: (of: Doubt) => boolean | undefined;
  /**
   * over says that Go has said clearly since what has become of a thing: that Azure has not made it, or that its
   * name is taken. What the vault has said of it before is over then. listed is for a name that the vault has, by
   * Go's look: a list without it is behind.
   */
  over: (of: Doubt, listed?: boolean) => void;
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
 * for: Go looks once more before it makes one. A thing that the list has then was made if the list did not have it
 * when the try began, if Go has sent it, and if that reading is the first one after the try and soon after it. One
 * that the vault had before, or may have had, or that somebody else may have made, is no reason to close the dialog.
 *
 * trouble says whether the dialog shows what went wrong with its last try, and settle takes that away.
 */
export function useDoubt(of: Doubt, { doubts, unread, came, doubt, has, over, made, close }: Doubts, trouble: boolean, settle: () => void) {
  const same = (c: Doubt, name = of.name) => c.kind === of.kind && c.name.toLowerCase() === name.toLowerCase();
  const held = doubts.some((d) => same(d));
  const [asked, setAsked] = useState<{ name: string; absent?: Came } | null>(null); // what got no clear answer here, and what the vault has said if its list has none of that name
  const [said, say] = useState(""); // what has come of the things in doubt that the alert is not about
  const before = useRef<boolean>(undefined); // whether the vault had the thing when the last try began, if its list could tell
  const began = useRef(0); // when that try began
  const heard = useRef(came);
  useEffect(() => {
    if (came === heard.current) return; // that was before this dialog
    heard.current = came;
    // The thing whose name is in the field is the one that was made, whichever dialog has asked for it.
    const mine = came.find((c) => same(c));
    if (mine?.item && ours(mine)) {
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
    /** says is what the alert about the last try means once the list has no such thing. Azure may still be making a new certificate then, so nobody is invited to ask for it once more. */
    says: asked?.absent && { title: `The list has no such ${of.kind}`, text: `${outcome(asked.absent)}${of.kind === Kind.Certificate && !of.imported ? "" : " You can try again: Strongroom looks first whether the name is still free."}` },
    /** line is what the dialog says while it does nothing else. Where its button does nothing, that is why. An alert that has said so can be gone by then: signing in again takes it away, and another dialog has never had it. */
    line: !held ? said : unread ? `The vault could not be read, so nobody knows whether it has this ${of.kind}.` : `Reading the vault again, to see whether it has this ${of.kind}…`,
    /** begin is for a new try: what was said about the last one is over. What the vault has before Go is asked is not what the try makes. */
    begin: () => {
      setAsked(null);
      say("");
      before.current = has(of);
      began.current = Date.now();
    },
    /** unanswered is for a try that got no clear answer, with what was thrown: Go's own words that it has sent the thing, or nothing of Go's. */
    unanswered: (e: unknown) => {
      setAsked({ name: of.name });
      doubt({ ...of, had: before.current, sent: problem(e).reason === Reason.Unsure, until: began.current + short });
    },
    /**
     * answered is for a clear answer that the thing was not made: Azure could not make it, or Go says why it has
     * sent nothing. Go's words that the name is taken, by a thing of the vault or by a deleted one, are about the
     * thing, and so is that Azure could not make it. Any other no says nothing of what the vault has.
     */
    answered: (why?: Problem) => (!why || [Reason.Exists, Reason.Deleted].includes(why.reason)) && over(of, why?.reason === Reason.Exists),
    /** left is for a try that somebody gives up on while Go is asked. It may be too late, and Azure may be at it. The window does not hear which. */
    left: () => doubt({ ...of, had: before.current }),
  };
}

type Props = Doubts & { vault: string };

/**
 * KeyDialog is where people choose what a new key is to be like. The page only says what they have chosen: Go
 * checks all of it, looks whether the name is free, and asks the user before it makes anything.
 */
export function KeyDialog(props: Props) {
  const { vault, unread, made, refresh, close } = props;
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
        doubtful.answered(why);
        if (why.reason === Reason.Unsure) doubtful.unanswered(e);
      },
    );
  };
  const cancel = () => {
    if (busy) doubtful.left();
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
