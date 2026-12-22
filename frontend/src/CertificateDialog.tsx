import { useContext, useEffect, useRef, useState, type FormEvent } from "react";
import { Kind, Making, problem, Reason, service, tried, until, type Problem } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import { Choice, curves, sizes, useDoubt, type Doubts } from "./KeyDialog";
import { Field, reveal } from "./SecretDialog";
import { typed } from "./Sidebar";
import { roleFor, Trouble } from "./Trouble";

const most = 10; // host names, which is what Go takes

type Props = Doubts & {
  vault: string;
  /** begun gets the name of a certificate that Azure has begun to make, and that nobody has seen yet, and Go's words about it: Azure may still be at it, or has made it and not shown it. */
  begun: (name: string, says: string) => void;
};

/**
 * CertificateDialog is where people choose what a new certificate is to be like: one that signs itself. The page
 * only says what they have chosen. Go checks all of it, looks whether the name is free, and asks the user before
 * Azure makes anything.
 */
export function CertificateDialog(props: Props) {
  const { vault, unread, made, begun, refresh, close } = props;
  const { session } = useContext(AppContext);
  const [name, setName] = useState("");
  const [commonName, setCommonName] = useState("");
  const [names, setNames] = useState("");
  const [months, setMonths] = useState("12");
  const [kind, setKind] = useState<"RSA" | "EC">("RSA");
  const [size, setSize] = useState(sizes[0]);
  const [curve, setCurve] = useState(curves[0]);
  const [busy, setBusy] = useState(false);
  const [trouble, setTrouble] = useState<{ problem: Problem; at?: "name" | "names" } | null>(null); // what went wrong, and at which field if it is about one
  const asking = useRef<AbortController>(null);
  const submit = useRef<HTMLButtonElement>(null);
  const fields = { name: useRef<HTMLInputElement>(null), names: useRef<HTMLTextAreaElement>(null) };
  useEffect(() => () => asking.current?.abort(), []);
  useEffect(() => setTrouble(null), [session.connection]); // signing in may have solved it
  const hosts = names.split(/[\s,]+/).filter(Boolean); // one on each line, and as somebody pastes them
  // What Go takes for a host name has letters, digits, dots and hyphens, with a star and a dot in front at most. A
  // name that is pasted can have something else that nobody sees, and Go's words about it would show a name that
  // looks right. So the line is told, and not the name. Go checks the rest of what a host name is.
  const odd = names.split("\n").findIndex((line) => line.split(/[\s,]+/).some((host) => host && !/^(\*\.)?[0-9A-Za-z.-]+$/.test(host)));
  // Go takes up to ten, and says so. The browser says both at the field, before anybody is asked.
  useEffect(() => {
    const wrong = hosts.length > most ? `A certificate is for up to ${most} host names.` : odd < 0 ? "" : `Line ${odd + 1} is not a host name. One has letters, digits, dots and hyphens, with *. in front at most. If it looks right, it may have a character that does not show: type it again.`;
    fields.names.current!.setCustomValidity(wrong);
  }, [hosts.length, odd]);
  // Whoever is told at a field what is wrong with it is there to change it.
  useEffect(() => {
    if (trouble?.at) fields[trouble.at].current!.focus();
  }, [trouble]);
  // As for a new key: after a try without a clear answer the certificate is not asked for again until the vault has been read.
  const doubtful = useDoubt({ kind: Kind.Certificate, name }, props, !!trouble, () => setTrouble(null));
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
    const spec = { name, commonName: commonName.trim(), names: hosts, months: Number(months), kind, size: kind === "RSA" ? size : 0, curve: kind === "EC" ? curve : "" };
    until(stop.signal, service.CreateCertificate(vault, spec)).then(
      (became) => {
        setBusy(false);
        if (!became) return; // the user has said no
        // Nothing is there after a failure or a stop, so the dialog stays: what was chosen can be changed and asked
        // for again. What Go says of it is all that anybody knows.
        if (became.outcome === Making.Failed || became.outcome === Making.Cancelled) {
          doubtful.answered(); // Azure is not making it, whatever the vault has said of it before
          return setTrouble({ problem: problem(became.message) });
        }
        if (became.item) made(became.item, became.message);
        else begun(name, became.message); // Azure is still at it, nobody has seen how it went, or Azure has made it and not shown it
        close();
      },
      (e) => {
        if (stop.signal.aborted) return;
        setBusy(false);
        const why = tried(e);
        // A name that is taken is about the name. What Go says about a host name begins with that name, in quotes.
        const at = [Reason.Exists, Reason.Deleted].includes(why.reason) ? "name" : why.reason === Reason.Other && hosts.some((host) => why.message.startsWith(`${JSON.stringify(host)} `)) ? "names" : undefined;
        setTrouble({ problem: why, at });
        doubtful.answered(why);
        if (why.reason === Reason.Unsure) doubtful.unanswered(e);
      },
    );
  };
  const cancel = () => {
    if (busy) doubtful.left();
    close();
  };

  const alert = trouble && (
    <div ref={reveal}>
      <Trouble problem={trouble.problem} vault={vault} change="make" kind={Kind.Certificate} says={doubtful.says} />
    </div>
  );

  return (
    <Dialog title={`New certificate in ${vault}`} close={cancel} stay={busy}>
      <p>Strongroom makes a certificate that signs itself: no certificate authority stands behind it.</p>
      <form onSubmit={create}>
        <fieldset disabled={busy}>
          <Field label="Name" error={trouble?.at === "name" && alert}>
            {(field) => <input {...field} {...typed} ref={fields.name} required pattern="[0-9A-Za-z\-]{1,127}" title="Letters, digits and hyphens" value={name} onChange={(e) => setName(e.target.value)} />}
          </Field>
          <Field label="Common name" hint="Whom the certificate is for, such as www.example.com.">
            {(field) => <input {...field} {...typed} required maxLength={64} pattern="(?= *[^ ])[\p{L}\p{Nd} .\-_*@\(\)']+" title="Up to 64 letters, digits, spaces and . - _ * @ ( ) ', and not spaces alone" value={commonName} onChange={(e) => setCommonName(e.target.value)} />}
          </Field>
          <Field label="Host names" hint={`One on each line, up to ${most}, such as www.example.com or *.example.com. You can leave this empty.`} error={trouble?.at === "names" && alert}>
            {(field) => <textarea {...field} {...typed} ref={fields.names} rows={3} value={names} onChange={(e) => setNames(e.target.value)} />}
          </Field>
          <Field label="Valid for, in months" hint="From 1 to 120.">
            {(field) => <input {...field} type="number" required min={1} max={120} value={months} onChange={(e) => setMonths(e.target.value)} />}
          </Field>
          <Choice label="Key" options={["RSA", "EC"]} text={(kind) => (kind === "EC" ? "Elliptic curve" : kind)} value={kind} set={setKind} />
          {kind === "RSA" ? <Choice label="Key size" options={sizes} text={(bits) => `${bits} bits`} value={size} set={setSize} /> : <Choice label="Curve" options={curves} value={curve} set={setCurve} />}
        </fieldset>
        {!trouble?.at && alert}
        {unread && (
          <div ref={reveal}>
            <Trouble problem={unread} vault={vault} role={roleFor(Kind.Certificate)} retry={refresh} />
          </div>
        )}
        <div className="buttons">
          <p role="status">{busy ? "Asking Azure…" : doubtful.line}</p>
          <button type="button" onClick={cancel}>
            Cancel
          </button>
          {/* The system asks next. */}
          <button ref={submit} className="primary" aria-disabled={busy || doubtful.held}>
            Create…
          </button>
        </div>
      </form>
    </Dialog>
  );
}
