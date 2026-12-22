import { Fragment, useContext, useEffect, useId, useRef, useState, type FormEvent } from "react";
import { Kind, Level, Reason, service, tried, type Problem, type Want } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import { kinds, plural } from "./items";
import { reveal } from "./SecretDialog";
import { capital, Trouble } from "./Trouble";

const levels = [Level.Read, Level.Write, Level.Delete];

type Props = {
  vault: string;
  /** ticked is what is ticked to begin with. */
  ticked: Want[];
  /**
   * changed gets what Go says once Azure has changed the policy, or once Go has found that the policy allows all of
   * it already, and what was ticked for it. The dialog goes then, and the vault does the same for both: a vault that
   * refuses what its policy allows does not go by that policy yet.
   */
  changed: (says: string, wants: Want[]) => void;
  /** kept is what the vault keeps back as it is now: a policy that lets the user read one of these shows in the vault. */
  kept: Kind[];
  /** refresh has the vault read again. */
  refresh: () => void;
  close: () => void;
};

/** says is what a problem means for a change of an access policy. Azure's management answers it, not the vault, so nothing is said that only a vault could say. */
const says = (p: Problem) =>
  ({
    [Reason.Unsure]: {
      title: "It is not clear whether that worked",
      text: `${p.intercepted ? "Something on your network answered instead of Azure. " : ""}Your access policy may have changed. Strongroom does not send the change again by itself.`,
    },
    [Reason.NotAllowed]: { title: "You may not change this vault's access policies", text: "That takes a role such as Key Vault Contributor on the vault. Someone who manages it can add what you need to its access policies." },
    // Only Go knows which of the two a vault goes by, and it has looked.
    [Reason.NoRole]: { title: "This vault uses Azure roles", text: 'An access policy would have no effect on it. Cancel, then refresh the vault: where it keeps you out for lack of a role, "Give yourself access" asks for one.' },
    [Reason.NotFound]: { title: "Azure does not know this vault any more", text: "Somebody may have deleted or moved it." },
    [Reason.Throttled]: { title: "Azure asks you to slow down", text: "Azure is getting too many requests. Wait a few seconds, then try again." },
  })[p.reason as string];

/**
 * PolicyDialog is where people tick what their own access policy on a vault
 * is to allow. The page only says what is ticked: Go looks whether the vault
 * uses access policies and what the user's entry has, turns the ticks into
 * Azure's words, and asks the user before it changes anything. While it does,
 * the dialog stays: whoever left would never hear what Azure has made of it.
 */
export function PolicyDialog({ vault, ticked, changed, kept, refresh, close }: Props) {
  const { session } = useContext(AppContext);
  const [wants, setWants] = useState(ticked);
  const [busy, setBusy] = useState(false);
  const [trouble, setTrouble] = useState<Problem | null>(null);
  const unsure = useRef<Kind[]>([]); // what the changes that got no clear answer here were to let the user read: the policy may allow it by now
  const submit = useRef<HTMLButtonElement>(null);
  const id = useId();
  const title = `Your access policy on ${vault}`;
  useEffect(() => setTrouble(null), [session.connection]); // signing in may have solved it
  // An alert that goes away takes its buttons along, and with them the keyboard if one of them had it. A dialog does
  // not get it back by itself.
  useEffect(() => {
    if (document.activeElement === document.body) submit.current!.focus();
  }, [!!trouble]);

  const has = (kind: Kind, level: Level) => wants.some((w) => w.kind === kind && w.level === level);
  // Strongroom lists what a vault has of a kind before it creates, deletes or brings back anything of it, and Go
  // refuses writing or deleting without reading. So reading is ticked with them, and held while one of them is.
  // Go adds nothing that the policy has already, so that costs nobody anything.
  const held = (kind: Kind) => has(kind, Level.Write) || has(kind, Level.Delete);
  const tick = (kind: Kind, level: Level, on: boolean) => {
    if (level === Level.Read && held(kind)) return;
    const rest = wants.filter((w) => w.kind !== kind || w.level !== level);
    setWants(!on ? rest : level === Level.Read || has(kind, Level.Read) ? [...rest, { kind, level }] : [...rest, { kind, level }, { kind, level: Level.Read }]);
    // What Go has said was about what was ticked then.
    setTrouble(null);
  };

  // Go checks all that it gets here, and asks the user before it changes anything.
  const send = (e: FormEvent) => {
    e.preventDefault();
    if (busy || !wants.length) return;
    submit.current!.focus(); // the boxes are about to let go of the keyboard
    setBusy(true);
    setTrouble(null);
    const asked = kinds.flatMap((kind) => levels.filter((level) => has(kind, level)).map((level) => ({ kind, level })));
    service.AllowMe(vault, asked).then(
      (got) => {
        setBusy(false);
        if (!got) return; // the user has said no
        changed(got.message, asked);
      },
      (e) => {
        setBusy(false);
        // What Go refuses comes with its reason. Anything else is no answer of Go's, so nobody knows whether it has
        // sent the change.
        const why = tried(e);
        setTrouble(why);
        if (why.reason === Reason.Unsure) unsure.current = [...unsure.current, ...kinds.filter((kind) => has(kind, Level.Read))];
      },
    );
  };
  // After no clear answer only the vault knows, where it shows what the policy allows: it keeps something back
  // that the change was to let the user read. Where it does not, reading it again shows nothing new: what the
  // user can do with a thing, they only find out by trying.
  const leave = () => {
    if (busy) return;
    if (unsure.current.some((kind) => kept.includes(kind))) refresh();
    close();
  };
  const unclear = trouble?.reason === Reason.Unsure;
  const next = kept.some((kind) => has(kind, Level.Read))
    ? { label: "Read the vault again", text: "Reading the vault again closes this, and shows what the vault lets you see by now.", run: leave }
    : { label: "Close", text: "Close this and try once more what the vault refused: that shows whether your policy allows it by now.", run: leave };

  return (
    <Dialog title={title} close={leave} stay={busy}>
      <p>Reading shows what is there and reads it, writing makes things and new versions of them, and deleting deletes them and brings them back.</p>
      <p>Strongroom adds what you tick to what your policy allows already, and never takes anything away. None of the ticks allows purging. Before anything changes, Strongroom asks you once more, and says all that the policy will allow then.</p>
      {/* A key that is held down presses again and again, and after a quick answer the next press would ask once more. */}
      <form onSubmit={send} onKeyDown={(e) => e.key === "Enter" && e.repeat && e.preventDefault()}>
        <fieldset disabled={busy}>
          <div className="ticks" role="group" aria-label={title} aria-describedby={`${id}hint`}>
            <span />
            {levels.map((level) => (
              <span key={level} id={id + level}>
                {capital(level)}
              </span>
            ))}
            {kinds.map((kind) => (
              <Fragment key={kind}>
                <span id={id + kind}>{plural[kind]}</span>
                {levels.map((level) => {
                  const stays = level === Level.Read && held(kind);
                  return (
                    <label key={level}>
                      <input type="checkbox" aria-labelledby={`${id + level} ${id + kind}`} aria-disabled={stays || undefined} aria-describedby={stays ? `${id}hint` : undefined} checked={has(kind, level)} onChange={(e) => tick(kind, level, e.target.checked)} />
                    </label>
                  );
                })}
              </Fragment>
            ))}
          </div>
          <p id={`${id}hint`} className="hint">
            Writing and deleting are of no use here without reading, so reading is ticked along with them and stays ticked.
          </p>
        </fieldset>
        {/* The dialog can be longer than the window, and its buttons stay in view over what comes here. */}
        {trouble && (
          <div ref={reveal}>
            <Trouble problem={trouble} says={says(trouble)} first={unclear ? next : undefined} />
          </div>
        )}
        <div className="buttons">
          {/* Where "Change policy…" does nothing, something says why. */}
          <p role="status">{busy ? "Asking Azure…" : !wants.length && "Nothing is ticked."}</p>
          <button type="button" aria-disabled={busy} onClick={leave}>
            Cancel
          </button>
          {/* After no clear answer, the next thing to do is to look at the vault or to try, and not to ask once more. */}
          <button ref={submit} className={unclear ? undefined : "primary"} aria-disabled={busy || !wants.length}>
            Change policy…
          </button>
        </div>
      </form>
    </Dialog>
  );
}
