import { useRef, useState, type FormEvent } from "react";
import { Reason, service, tried, type Copied, type Problem, type Vault } from "./api";
import { Dialog } from "./Dialog";
import { useFar } from "./hooks";
import * as Icon from "./icons";
import { some } from "./ImportDialog";
import { Field } from "./SecretDialog";
import { typed } from "./Sidebar";
import { Trouble } from "./Trouble";

/** Copying is what the user wants to copy: what the list shows, what is selected of it, or one secret, which can get another name. */
export type Copying = { names: string[]; one?: boolean; picked?: boolean };

type Props = Copying & {
  vault: string;
  /** to is the vault that a comparison has not found them in. It is chosen at first. */
  to?: string;
  /** vaults are those that Azure lists. Go takes no other to copy to. */
  vaults: Vault[];
  /** changed says that a vault may have new secrets. */
  changed: (vault: string) => void;
  close: () => void;
};

/**
 * CopyDialog has secrets copied to another vault. The page only names them: Go
 * asks the user, and reads and sends the values. While it does, the dialog
 * stays: whoever left would never hear what was created, and giving up on Go
 * would cut off a change that is on its way. People can ask Go to stop instead.
 */
export function CopyDialog({ vault, names, one, picked, vaults, changed, close, ...first }: Props) {
  const [to, setTo] = useState(first.to ?? "");
  const [name, setName] = useState(one ? names[0] : "");
  const [busy, setBusy] = useState(false);
  const [stopping, setStopping] = useState(false); // from the user's wish for an end until the next copy
  const [trouble, setTrouble] = useState<Problem | null>(null);
  const [done, setDone] = useState<Copied | null>(null);
  const submit = useRef<HTMLButtonElement>(null);
  const far = useFar(busy);

  const here = (v: string) => v.toLowerCase() === vault.toLowerCase();
  // Only one secret can stay where it is, under another name.
  const choices = vaults.filter((v) => one || !here(v.name)).sort((a, b) => a.name.localeCompare(b.name));
  const chosen = choices.find((v) => v.name === to);
  const facts = [chosen?.subscription, chosen?.resourceGroup, chosen?.location].filter(Boolean);
  const same = one && here(to) && name.toLowerCase() === names[0].toLowerCase();
  // What was said is about the choice that it was said for.
  const forget = () => {
    setStopping(false);
    setTrouble(null);
    setDone(null);
  };

  // The browser has checked the fields. Go asks the user before it reads anything.
  const copy = (e: FormEvent) => {
    e.preventDefault();
    if (busy) return;
    submit.current!.focus(); // the fields are about to let go of the keyboard
    setBusy(true);
    setStopping(false);
    setTrouble(null);
    setDone(null);
    service.CopySecrets(vault, names, to, one && name !== names[0] ? name : "").then(
      (result) => {
        setBusy(false);
        if (!result) return; // the user has said no, or stop before Go could ask
        setDone(result);
        changed(to);
      },
      (e) => {
        // What Go refuses comes with its reason, and has copied nothing. Anything else is no answer of Go's, so
        // nobody knows how far the copy has come.
        const why = tried(e);
        setBusy(false);
        setTrouble(why);
        if (why.reason === Reason.Unsure) changed(to);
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
  const left = done?.left ?? [];
  const missing = done?.missing ?? [];
  const rest = done?.rest ?? [];
  // Go says which of the two vaults the trouble is with, and what the secret is called there.
  const at = done?.failed ? `at ${done.failed} in ${done.vault}` : "";
  const end = done?.problem ? ` before it stopped${at && ` ${at}`}` : rest.length ? " before you stopped it" : "";
  // Go has answered with nothing: it has ended before it could ask the user.
  const early = stopping && !busy && !done && !trouble;
  return (
    <Dialog title={one ? `Copy ${names[0]}` : `Copy ${names.length === 1 ? "1 secret" : `${names.length} secrets`} from ${vault}`} close={close} stay={busy}>
      <p>
        {one ? "The current version" : picked ? "The current version of each selected secret" : `The current version of each secret that ${first.to ? `only ${vault} has` : "the list shows"}`} goes to the vault that you choose, with its content type, tags and dates. Secrets that are there
        already stay as they are.
      </p>
      <form onSubmit={copy}>
        <fieldset disabled={busy}>
          <Field label="To" hint={chosen ? facts.flatMap((text, i) => [i > 0 && " / ", <bdi key={i}>{text}</bdi>]) : "Only vaults that Azure lists for you in this tenant."}>
            {(field) => (
              <span className="select">
                <select
                  {...field}
                  required
                  value={to}
                  onChange={(e) => {
                    setTo(e.target.value);
                    forget();
                  }}
                >
                  <option value="" disabled>
                    Choose a vault
                  </option>
                  {choices.map((v) => (
                    <option key={v.name}>{v.name}</option>
                  ))}
                </select>
                <Icon.Chevron />
              </span>
            )}
          </Field>
          {one && (
            <Field label="Name" hint={`In ${vault} itself, the copy needs another name.`}>
              {(field) => (
                <input
                  {...field}
                  {...typed}
                  ref={(field) => field?.setCustomValidity(same ? "A copy in the same vault needs another name." : "")}
                  required
                  pattern="[0-9A-Za-z\-]{1,127}"
                  title="Letters, digits and hyphens"
                  value={name}
                  onChange={(e) => {
                    setName(e.target.value);
                    forget();
                  }}
                />
              )}
            </Field>
          )}
        </fieldset>
        {trouble && <Trouble problem={trouble} vault={trouble.reason === Reason.Unsure ? to : undefined} change="copy" />}
        <div role="status" className="outcome">
          {busy && <p>{!stopping ? "Copying…" : far?.of ? "Stopping after the secret that is on its way…" : "Stopping…"}</p>}
          {early && <p>No secrets were copied to {to} before you stopped it.</p>}
          {done && (
            <>
              {done.problem && done.vault && !at ? (
                <p>Nothing was copied, because {done.vault} did not say what it has.</p>
              ) : at && !created.length ? (
                // The one where it has stopped may have been created as well.
                <p>It stopped {at}.</p>
              ) : (
                <p>
                  {created.length === 1 ? "1 secret was copied" : `${created.length || "No"} secrets were copied`} to {to}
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
              {left.length > 0 && (
                <p>
                  {left.length} {left.length === 1 ? "was left out, because it is disabled or belongs to a certificate" : "were left out, because they are disabled or belong to certificates"}: {some(left)}.
                </p>
              )}
              {missing.length > 0 && (
                <p>
                  {missing.length} {missing.length === 1 ? "is" : "are"} not in {vault} any more: {some(missing)}.
                </p>
              )}
              {rest.length > 0 && (
                <p>
                  {rest.length} {rest.length === 1 ? "was" : "were"} not tried: {some(rest)}.
                </p>
              )}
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
        {done?.problem && <Trouble problem={done.problem} vault={done.vault} change="copy" />}
        <div className="buttons">
          {busy ? (
            <button type="button" aria-disabled={stopping} onClick={stop}>
              Stop
            </button>
          ) : (
            !done && (
              <button type="button" onClick={close}>
                Cancel
              </button>
            )
          )}
          <button ref={submit} className={done ? undefined : "primary"} aria-disabled={busy}>
            Copy
          </button>
          {done && (
            <button type="button" autoFocus className="primary" onClick={close}>
              Done
            </button>
          )}
        </div>
      </form>
    </Dialog>
  );
}
