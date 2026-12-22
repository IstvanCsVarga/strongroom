import { useContext, useEffect, useRef, useState, type FormEvent, type ReactNode } from "react";
import { Kind, problem, Reason, service, tried, until, type CertificateFile, type Problem } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import { enter } from "./hooks";
import { outcome, useDoubt, type Doubts } from "./KeyDialog";
import { Field, reveal } from "./SecretDialog";
import { typed } from "./Sidebar";
import { roleFor, Trouble } from "./Trouble";

type Props = Doubts & { vault: string };

/** start is what a file is called, for a sentence: all of it, or how it begins. Whoever made the file has chosen its name, and Go lets 255 characters through. */
const start = (name: string, most = 60) => ([...name].length > most ? `${[...name].slice(0, most).join("")}…` : name);

/**
 * CertificateFileDialog is where people choose a file that holds a certificate with its private key, and say what
 * the certificate is to be called in the vault. Go has the user choose the file, reads it and keeps it: the page
 * hears what the file is called and what it needs, and never has the file or where it is. Go asks the user before
 * it sends anything to Azure.
 */
export function CertificateFileDialog(props: Props) {
  const { vault, unread, made, refresh, close } = props;
  const { session } = useContext(AppContext);
  // The file that Go keeps for this vault, as far as the page knows: the one that Go has said last that it has.
  const [file, setFile] = useState<CertificateFile | null>(null);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState<"" | "choosing" | "sending">("");
  const [trouble, setTrouble] = useState<{ problem: Problem; at?: "name" | "password" } | null>(null); // what went wrong, and at which field if it is about one
  // What has become of the file that the dialog showed, where the user is not at it: the keyboard is on a button
  // then, and a screen reader hears what the line of the dialog says.
  const [note, setNote] = useState<ReactNode>("");
  const asking = useRef<AbortController>(null);
  const chooser = useRef<HTMLButtonElement>(null);
  const submit = useRef<HTMLButtonElement>(null);
  // The password of the file is in the field where it was typed, and nowhere else: the page keeps no copy, and
  // reads it there when it hands it to Go. React would write what it keeps for a field into an attribute of it.
  // The field goes with the file, and with the dialog.
  const fields = { name: useRef<HTMLInputElement>(null), password: useRef<HTMLInputElement>(null) };
  useEffect(() => () => asking.current?.abort(), []);
  useEffect(() => setTrouble(null), [session.connection]); // signing in may have solved it
  // Go keeps a file for the session that it was chosen in. A new sign-in is a new session, also of the same
  // account, so Go has no file after it, and the dialog shows none. The field with the password goes with the file.
  useEffect(() => {
    if (!file) return; // as when the dialog has just opened
    setFile(null);
    setNote("Strongroom does not keep a file when you sign in again. Choose the file again.");
  }, [session.connection]);
  // The keyboard begins at the one thing to do here. The button that was pressed goes away with the file that it
  // has brought or taken away, and a dialog does not get the keyboard back by itself.
  useEffect(() => (file ? fields.name : chooser).current!.focus(), [!file]);
  // Whoever is told at a field what is wrong with it is there to change it, and types over what is there.
  useEffect(() => {
    if (trouble?.at) enter(fields[trouble.at].current);
  }, [trouble]);
  // As for a new key: after a try without a clear answer no certificate of that name is asked for until the vault has been read.
  const doubtful = useDoubt({ kind: Kind.Certificate, name, imported: true }, props, !!trouble, () => setTrouble(null));
  // An alert that goes away takes its buttons along, and with them the keyboard if one of them had it.
  useEffect(() => {
    if (document.activeElement === document.body) (submit.current ?? chooser.current)!.focus();
  }, [!!trouble, !!unread]);

  const choose = () => {
    if (busy) return;
    setBusy("choosing");
    setNote("");
    const stop = (asking.current = new AbortController());
    until(stop.signal, service.ChooseCertificateFile(vault)).then(
      (chosen) => {
        setBusy("");
        if (!chosen) return; // nobody has chosen one, and Go keeps what it has
        setFile(chosen);
        // The first file takes the keyboard to the name. One that takes the place of another leaves it on the button.
        const called = chosen.file ? <>The file is <bdi>{start(chosen.file)}</bdi> now</> : "Another file is chosen now";
        if (file) setNote(<>{called}, and {chosen.needsPassword ? "the field for its password is empty" : "it needs no password"}.</>);
        if (fields.password.current) fields.password.current.value = ""; // which was that of the file before
        setTrouble(null); // and so was what went wrong
      },
      (e) => {
        if (stop.signal.aborted) return;
        setBusy("");
        const why = problem(e);
        // A choice that Strongroom cannot use takes the place of the file before as well, so Go may keep none now.
        // Where Go has opened no dialog, nobody has chosen anything, and Go keeps what it has.
        if (why.reason !== Reason.NotNow) setFile(null);
        setTrouble({ problem: why });
        doubtful.begin(); // the alert is about the file now, so the line says what has come of a certificate in doubt
      },
    );
  };
  // The browser has checked the fields. Go opens the file with the password and asks the user before it sends anything.
  const send = (e: FormEvent) => {
    e.preventDefault();
    if (!file || busy || doubtful.held) return;
    submit.current!.focus(); // the fields are about to let go of the keyboard
    setBusy("sending");
    setTrouble(null);
    setNote("");
    doubtful.begin();
    const stop = (asking.current = new AbortController());
    until(stop.signal, service.ImportCertificate(vault, name, fields.password.current?.value ?? "")).then(
      (imported) => {
        setBusy("");
        if (!imported) return; // the user has said no, and Go keeps the file
        made(imported, outcome({ kind: Kind.Certificate, name: imported.name, imported: true, had: false, sent: true, item: imported }));
        close();
      },
      (e) => {
        if (stop.signal.aborted) return;
        setBusy("");
        const why = tried(e);
        const at = why.reason === Reason.WrongPassword && file.needsPassword ? "password" : [Reason.Exists, Reason.Deleted].includes(why.reason) ? "name" : undefined;
        setTrouble({ problem: why, at });
        doubtful.answered(why);
        // Go keeps the file after its own no and after Azure's. It has none any more if it says so, and keeps none
        // that Azure may have. The password goes with the file.
        if (why.reason !== Reason.NoFile && why.reason !== Reason.Unsure) return;
        setFile(null);
        if (why.reason === Reason.Unsure) doubtful.unanswered(e);
      },
    );
  };
  const cancel = () => {
    if (busy === "sending") doubtful.left();
    close();
  };

  const alert = trouble && (
    <div ref={reveal}>
      <Trouble problem={trouble.problem} vault={vault} change="import" kind={Kind.Certificate} says={doubtful.says} />
    </div>
  );

  return (
    <Dialog title={`Import a certificate into ${vault}`} close={cancel} stay={!!busy}>
      {!file && <p>Choose a file that holds a certificate with its private key: a PFX file, which can end in .pfx or .p12, or a PEM file. Strongroom asks you before it sends anything to Azure.</p>}
      <form onSubmit={send}>
        {file && (
          <>
            {/* Not in what is switched off while Go is asked: the button would let go of the keyboard. */}
            <fieldset className="field">
              <legend>File</legend>
              {/* Whoever made the file has chosen its name. It is text, on one line, and a long one is cut. */}
              <p className="file">{file.file ? <bdi title={file.file}>{file.file}</bdi> : "The file that you have chosen"}</p>
              <p className="hint">
                {!file.file && "Its name cannot be shown here. "}
                {file.kind === "pem" ? "A PEM file." : `A PFX file that opens ${file.needsPassword ? "with" : "without"} a password.`}
              </p>
              <button type="button" ref={chooser} aria-disabled={!!busy} onClick={choose}>
                Choose another file…
              </button>
            </fieldset>
            <fieldset disabled={!!busy}>
              <Field label="Name" hint="What the certificate is called in the vault." error={trouble?.at === "name" && alert}>
                {(field) => <input {...field} {...typed} ref={fields.name} required pattern="[0-9A-Za-z\-]{1,127}" title="Letters, digits and hyphens" value={name} onChange={(e) => setName(e.target.value)} />}
              </Field>
              {file.needsPassword && (
                <Field label="Password" hint="It opens the file. It goes to Azure with the file, and Strongroom does not keep it." error={trouble?.at === "password" && alert}>
                  {(field) => <input {...field} {...typed} ref={fields.password} type="password" required />}
                </Field>
              )}
            </fieldset>
          </>
        )}
        {!trouble?.at && alert}
        {unread && (
          <div ref={reveal}>
            <Trouble problem={unread} vault={vault} role={roleFor(Kind.Certificate)} retry={refresh} />
          </div>
        )}
        <div className="buttons">
          <p role="status">
            {busy === "choosing" ? "Waiting for you to choose a file…" : busy ? "Asking Azure…" : note}
            {!busy && note && doubtful.line && " "}
            {!busy && doubtful.line}
          </p>
          <button type="button" onClick={cancel}>
            Cancel
          </button>
          {file ? (
            // The system asks next.
            <button ref={submit} className="primary" aria-disabled={!!busy || doubtful.held}>
              Import…
            </button>
          ) : (
            <button type="button" ref={chooser} className="primary" aria-disabled={!!busy} onClick={choose}>
              Choose a file…
            </button>
          )}
        </div>
      </form>
    </Dialog>
  );
}
