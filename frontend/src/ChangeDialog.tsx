import { useEffect, useRef, useState } from "react";
import { service, type Changed } from "./api";
import { Dialog } from "./Dialog";
import { useFar } from "./hooks";
import { some } from "./ImportDialog";
import { Trouble } from "./Trouble";

/** Report is what Go says has come of each secret. Those in tied have two versions from the same second, so nobody knows which is the current one. */
export type Report = Changed;

/** Changing is what the user wants done to several secrets, and what Go says of it once it has ended. */
export type Changing = { how: "delete" | "on" | "off"; names: string[]; done?: Report };

const switched = "Nothing is switched before you have said yes.";
const words = {
  delete: { title: "Delete", where: "from", first: "Nothing is deleted before you have said yes.", busy: "Deleting…", done: "deleted", already: "so" },
  on: { title: "Switch on", where: "in", first: switched, busy: "Switching on…", done: "switched on", already: "on" },
  off: { title: "Switch off", where: "in", first: switched, busy: "Switching off…", done: "switched off", already: "off" },
};

/** count is a number of secrets in words. */
export const count = (n: number) => (n === 1 ? "1 secret" : `${n.toLocaleString("en")} secrets`);

/** every lists all the names. */
const every = (names: string[]) => names.join(", ");

/** complete says that all of it was done, so that there is nothing to explain. */
export const complete = (r: Report) => !!r.done?.length && !r.problem && !r.failed && ![r.already, r.managed, r.unkept, r.meanwhile, r.tied, r.missing, r.rest].some((left) => left?.length);

/** told says what was done, in one line. */
export const told = (how: Changing["how"], names: string[]) => `${names.length === 1 ? `${names[0]} was` : `${count(names.length)} were`} ${words[how].done}.`;

/**
 * ChangeDialog is there while Go deletes several secrets, or switches them on
 * or off, and afterwards if there is something to explain. The page only names
 * them: Go asks the user once for all of them. Until Go has answered, the
 * dialog stays: whoever left would never hear what was changed, and giving up
 * on Go would cut off a change that is on its way. People can ask Go to stop
 * instead. Nothing here sends a change again.
 */
export function ChangeDialog({ vault, how, names, done, close }: Changing & { vault: string; close: () => void }) {
  const [stopping, setStopping] = useState(false);
  const end = useRef<HTMLButtonElement>(null);
  const busy = !done;
  const far = useFar(busy);
  // Not on Stop, where the key that is still down from the button before would end it before Go
  // could ask. At the end Stop goes away, and the keyboard would go with it.
  useEffect(() => end.current!.focus(), [busy]);
  const stop = () => {
    if (stopping) return;
    setStopping(true);
    service.StopCreating();
  };
  const say = words[how];
  // After the last deletion Go waits for Azure to finish them all. They are all sent by then, so none is on its way.
  const waiting = how === "delete" && !!far?.of && far.done === far.of;
  const changed = done?.done ?? [];
  // One yes is for at most 50 secrets, and what has come of each of those is said by name: after a deletion that
  // has stopped half way, nothing else tells which ones are gone. What Go has left out before it asked can be any
  // number, so those have their first names.
  const line = (left: string[] | null | undefined, one: string, more: string, list = some) =>
    !!left?.length && (
      <p>
        {left.length} {left.length === 1 ? one : more}: {list(left)}.
      </p>
    );
  return (
    <Dialog title={`${say.title} ${count(names.length)} ${say.where} ${vault}`} close={close} stay={busy}>
      <div role="status" className="outcome">
        {/* Until the yes, Go reads the list of the vault and asks. It only says how many secrets there are to change once it has begun. */}
        {busy && <p>{waiting ? "Waiting for Azure to finish…" : !stopping ? (far?.of ? say.busy : say.first) : far?.of ? "Stopping after the secret that is on its way…" : "Stopping…"}</p>}
        {done && (
          <>
            {/* The one where it has stopped may have been changed as well, so nobody hears that none was. */}
            {(changed.length > 0 || !done.failed) && (
              <p>
                {changed.length === 1 ? "1 secret was" : `${changed.length || "No"} secrets were`} {say.done}
                {changed.length > 0 && `: ${every(changed)}`}.
              </p>
            )}
            {line(done.already, `was ${say.already} already and stays as it is`, `were ${say.already} already and stay as they are`)}
            {line(done.managed, "belongs to a certificate and stays as it is", "belong to certificates and stay as they are")}
            {line(done.unkept, "could not be brought back and stays as it is", "could not be brought back and stay as they are")}
            {line(done.meanwhile, "has changed since the question and stays as it is", "have changed since the question and stay as they are", every)}
            {line(
              done.tied,
              "has two versions from the same second, so it is not clear which is the current one, and stays as it is",
              "have two versions from the same second, so it is not clear which is the current one, and stay as they are",
              every,
            )}
            {line(done.missing, `is not in ${vault} any more`, `are not in ${vault} any more`)}
            {done.problem ? <p>{done.failed ? `It stopped at ${done.failed}.` : "It stopped early."}</p> : !!done.rest?.length && <p>You stopped it.</p>}
            {line(done.rest, "was not tried", "were not tried", every)}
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
      {done?.problem && <Trouble problem={done.problem} vault={vault} change={how === "delete" ? "delete several" : "switch several"} />}
      <div className="buttons">
        {busy && (
          <button aria-disabled={stopping} onClick={stop}>
            Stop
          </button>
        )}
        {/* A key that went down before the end, or that is held, would close what nobody has read yet: Enter presses
            again and again while it is down, and Space when it comes up. Tab still leads to Stop. */}
        <button ref={end} className="primary" aria-disabled={busy} onKeyDown={(e) => (busy || e.repeat) && e.key !== "Tab" && e.preventDefault()} onClick={() => busy || close()}>
          Done
        </button>
      </div>
    </Dialog>
  );
}
