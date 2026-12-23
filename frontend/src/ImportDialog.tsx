import { useState } from "react";
import { Reason, service, tried, type Imported, type Problem } from "./api";
import { Dialog } from "./Dialog";
import { useFar } from "./hooks";
import { Trouble } from "./Trouble";

type Props = {
  vault: string;
  /** changed says that the vault may have new secrets. */
  changed: () => void;
  close: () => void;
};

/** some lists the first names. */
export const some = (names: string[]) => (names.length > 12 ? `${names.slice(0, 12).join(", ")} and ${names.length - 12} more` : names.join(", "));

/**
 * ImportDialog creates the secrets in a file. Go has the user choose it, and
 * reads it: the page never gets to see any of it. While Go is at it, the dialog
 * stays: whoever left would never hear what was created, and giving up on Go
 * would cut off a change that is on its way. People can ask Go to stop instead.
 */
export function ImportDialog({ vault, changed, close }: Props) {
  const [busy, setBusy] = useState(false);
  const [stopping, setStopping] = useState(false); // from the user's wish for an end until the next import
  const [trouble, setTrouble] = useState<Problem | null>(null);
  const [done, setDone] = useState<Imported | null>(null);
  const far = useFar(busy);

  const choose = () => {
    if (busy) return;
    setBusy(true);
    setStopping(false);
    setTrouble(null);
    setDone(null);
    service.ImportSecrets(vault).then(
      (result) => {
        setBusy(false);
        if (!result) return; // no file, a no, or stop before Go could ask
        setDone(result);
        changed();
      },
      (e) => {
        // What Go refuses comes with its reason, and has created nothing. Anything else is no answer of Go's, so
        // nobody knows how far the import has come.
        const why = tried(e);
        setBusy(false);
        setTrouble(why);
        if (why.reason === Reason.Unsure) changed();
      },
    );
  };
  const stop = () => {
    if (stopping) return;
    setStopping(true);
    service.StopCreating();
  };
  const created = done?.created ?? [];
  const skipped = done?.skipped ?? [];
  const deleted = done?.deleted ?? [];
  const rest = done?.rest ?? [];
  const at = done?.failed ? `at ${done.failed}` : "";
  const end = done?.problem ? ` before it stopped${at && ` ${at}`}` : rest.length ? " before you stopped it" : "";
  // Go has answered with nothing: it has ended before it could ask the user.
  const early = stopping && !busy && !done && !trouble;
  return (
    <Dialog title={`Import secrets into ${vault}`} close={close} stay={busy}>
      {!done && (
        <p>
          Choose a CSV file. Its first line names the columns: <code>name</code>, <code>value</code> and, if you like, <code>content type</code>. Secrets that the vault already has stay as they are.
        </p>
      )}
      {trouble && <Trouble problem={trouble} vault={vault} change="import" />}
      <div role="status" className="outcome">
        {busy && <p>{!stopping ? "Importing…" : far?.of ? "Stopping after the secret that is on its way…" : "Stopping…"}</p>}
        {early && <p>No secrets were created before you stopped it.</p>}
        {done && (
          <>
            {at && !created.length ? (
              // The one where it has stopped may have been created as well.
              <p>It stopped {at}.</p>
            ) : (
              <p>
                {created.length === 1 ? "1 secret was created" : `${created.length || "No"} secrets were created`}
                {end}.
              </p>
            )}
            {skipped.length > 0 && (
              <p>
                {skipped.length} {skipped.length === 1 ? "was there already and stays as it is" : "were there already and stay as they are"}: {some(skipped)}.
              </p>
            )}
            {deleted.length > 0 && (
              <p>
                {deleted.length} {deleted.length === 1 ? "was left out, because a deleted secret or certificate has its name" : "were left out, because deleted secrets or certificates have their names"}: {some(deleted)}.
              </p>
            )}
            {rest.length > 0 && (
              <p>
                {rest.length} {rest.length === 1 ? "was" : "were"} not tried: {some(rest)}.
              </p>
            )}
            <p>The file still has all the values. Delete it if you do not need it any more.</p>
          </>
        )}
      </div>
      {/* Not where screen readers listen: they would say every number. */}
      {!!far?.of && (
        <div className="outcome">
          <p className="hint">
            {far.done} of {far.of} so far.
          </p>
        </div>
      )}
      {done?.problem && <Trouble problem={done.problem} vault={vault} change="import" />}
      <div className="buttons">
        {busy ? (
          <button aria-disabled={stopping} onClick={stop}>
            Stop
          </button>
        ) : (
          !done && <button onClick={close}>Cancel</button>
        )}
        {(!done || !!end) && (
          <button className={done ? undefined : "primary"} aria-disabled={busy} onClick={choose}>
            Choose a file…
          </button>
        )}
        {done && (
          <button autoFocus className="primary" onClick={close}>
            Done
          </button>
        )}
      </div>
    </Dialog>
  );
}
