import { useContext, useEffect, useId, useRef, useState, type FormEvent } from "react";
import { Kind, Outcome, Place, problem, Reason, Refusal, service, type Activation, type Eligibility, type EligibleRole, type Problem } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import { date } from "./format";
import type { Loaded } from "./hooks";
import * as Icon from "./icons";
import { kinds, named } from "./items";
import { Field, reveal } from "./SecretDialog";
import { typed } from "./Sidebar";
import { capital, Trouble } from "./Trouble";

type Props = {
  vault: string;
  /**
   * found is what Go has read last for the vault, and reads again when asked. Go activates nothing else for it. It
   * is busy while the vault or its roles are read again, and has no roles where there is nothing to activate.
   */
  found: Loaded<Eligibility>;
  /** secrets tells whether the user is kept from the secrets: they most often want the values then, which not every role reads. */
  secrets: boolean;
  /** values tells whether the dialog is for the values of secrets alone, which the vault refuses where it lists them. */
  values: boolean;
  /** unasked says why Go has not looked for roles, where it has not. Only Go knows that there is none. */
  unasked?: string;
  /**
   * hold keeps the dialog whatever becomes of the vault: a request is with Go, and only the dialog says what comes
   * of it. It lets go again if the user says no to Go's question: nothing was sent then.
   */
  hold: (on: boolean) => void;
  /**
   * active gets what Go says once a role is active, what of the vault that role opens, and whether it reads the
   * values of secrets: that can take some minutes then. It gets nothing if the role only may be active. Either
   * way the vault is read again, and the dialog goes.
   */
  active: (says?: string, opens?: Kind[], values?: boolean) => void;
  close: () => void;
};

// The times that a role can be asked for. Go takes 30 minutes to 8 hours.
const times = [30, 60, 120, 240, 480];
const span = (minutes: number) => (minutes < 60 ? `${minutes} minutes` : minutes === 60 ? "1 hour" : `${minutes / 60} hours`);

/** opens is what of a vault a role lets somebody see. */
const opens = (r: EligibleRole) => r.reads ?? [];

/** limits says what a role leaves closed: kinds of what is in a vault, and the values of the secrets that it lists. */
const limits = (r: EligibleRole) => {
  const names = !r.values && opens(r).includes(Kind.Secret);
  if (opens(r).length === kinds.length) return names ? " Shows names only. The values of secrets stay closed." : "";
  return ` Opens ${named(opens(r))} only${!names ? "" : opens(r).length > 1 ? ", without the values of secrets" : ", without their values"}.`;
};

/** unknown tells Go's no to a role that it has not read for this vault, or not in this session. Reading the roles again helps then, and for nothing else. */
const unknown = (p: Problem) => p.reason === Reason.UnknownRole;

/** slow is what it means that Azure's management is busy, which answers a request and a look for the roles. The vault is not. */
const slow = { title: "Azure asks you to slow down", text: "Azure is getting too many requests. Wait a few seconds, then try again." };

/**
 * says is what a problem means for a request. Azure's management answers it, not the vault, so nothing is said that
 * only a vault could say. Where the request is for the values, the vault is open, and only a value that is asked for
 * again shows whether the role is active.
 */
const says = (p: Problem, values: boolean) =>
  ({
    [Reason.Unsure]: {
      title: "It is not clear whether that worked",
      text: `${p.intercepted ? "Something on your network answered instead of Azure. " : ""}The role may be active. ${values ? "Cancel, then try the value again in a few minutes." : "Cancel to see whether the vault opens, which can take Azure some minutes."}`,
    },
    [Reason.NotAllowed]: { title: "Azure does not let you activate this role", text: "Ask whoever gave it to you." },
    [Reason.NotFound]: { title: "It is not there any more", text: "Somebody may have taken the role away, or removed what it is for. Cancel, then try the vault again." },
    [Reason.Throttled]: slow,
  })[p.reason as string];

/**
 * pending is what a request that Azure has, for a role that is not active yet, means where it is for the values.
 * Go's words for it say to try the vault again. The vault is open there, and the value is what to try.
 */
const pending: Partial<Record<Outcome, string>> = {
  [Outcome.Waiting]: "Azure has the request, but somebody has to approve it before the role is active. Ask whoever approves this role, then try the value again.",
  [Outcome.Started]: "Azure has the request, but has not said yet that the role is active. Try the value again in a few minutes.",
};

/**
 * ActivateDialog asks for a role that the user's company gives them for a time.
 * The page only says which of the roles that Go has found, for how long and
 * why. Go knows what the role is and where it is for, asks the user, and sends
 * the request. While it does, the dialog stays: whoever left would never hear
 * what Azure has made of the request. Nor does the vault take it away then, if
 * something else reads it again meanwhile.
 */
export function ActivateDialog({ vault, found, secrets, values, unasked, hold, active, close }: Props) {
  const { session } = useContext(AppContext);
  const roles = found.value?.roles ?? [];
  // Until the user chooses, it is the first one, which reaches the least. Where they are kept from the secrets, it
  // is the first one that reads their values, if there is one.
  const [wanted, want] = useState<EligibleRole>();
  // Roles that Go has read again are the same under other names.
  const role =
    roles.find((r) => r.handle === wanted?.handle) ?? roles.find((r) => r.name === wanted?.name && r.where === wanted?.where) ?? (secrets ? roles.find((r) => r.values) : undefined) ?? roles[0];
  // The one that is chosen stays the chosen one when the roles are read again, whoever has chosen it: another one
  // may come first then. If it is not among them any more, another one is chosen, and the dialog says so: Go's
  // question will be about that one.
  const [moved, setMoved] = useState(false);
  if (role && role !== wanted) {
    want(role);
    if (wanted && (role.name !== wanted.name || role.where !== wanted.where)) setMoved(true);
  }
  const [minutes, setMinutes] = useState(60);
  const [why, setWhy] = useState("");
  const [busy, setBusy] = useState(false);
  const [trouble, setTrouble] = useState<Problem | null>(null);
  // What has become of a request after which the dialog stays, and what the request was for. It is said as long as
  // that is what is chosen: a change that the user takes back makes it the same request again, which Azure has.
  const [answer, setAnswer] = useState<{ got: Activation; role: EligibleRole; minutes: number; why: string } | null>(null);
  // Where there is no role to choose any more, the last one that was chosen counts.
  const last = role ?? wanted;
  const said = answer && last?.name === answer.role.name && last.where === answer.role.where && minutes === answer.minutes && why === answer.why ? answer.got : null;
  // Whether the roles are read once more, because Go did not know the one that was asked for. That begins a moment
  // after the dialog has asked for it. Until then they are not the roles that Go has found when it looked again.
  // The moment is over once the dialog has been drawn with what it asked for: from then on the roles are being read,
  // or Go has answered already, which it can before anything is drawn while they are being read.
  const [again, setAgain] = useState<"" | "asked" | "begun">("");
  useEffect(() => {
    if (again === "asked") setAgain("begun");
  }, [again]);
  const unsure = useRef(false); // whether a request has got no clear answer here, so that a role may be active
  const submit = useRef<HTMLButtonElement>(null);
  const done = useRef<HTMLButtonElement>(null);
  const time = useRef<HTMLSelectElement>(null);
  const reason = useRef<HTMLInputElement>(null);
  const label = useId();
  useEffect(() => setTrouble(null), [session.connection]); // signing in may have solved it
  // Azure's no to something that the user can change here is said at that field, and the keyboard goes there.
  const tooLong = said?.refusal === Refusal.TooLong;
  const noReason = said?.refusal === Refusal.NeedsReason;
  const sent = !!said && said.outcome !== Outcome.Refused; // Azure has the request, so there is nothing to cancel
  // The keyboard goes there when Azure has answered, and not when the user's typing makes it that request again.
  useEffect(() => {
    if (tooLong) time.current!.focus();
    if (noReason) reason.current!.focus();
    if (sent) done.current!.focus();
  }, [answer]);
  // What went wrong, and what the dialog has looked for, was about the choice as it was then.
  const changed = () => {
    setTrouble(null);
    setAgain("");
    setMoved(false);
  };
  const open = !busy && !found.busy && again !== "asked" && !!role; // there is something to choose
  // Azure has the request for what is chosen. Another one is for another role or time, or with another reason.
  const ready = open && !sent;

  // Go asks the user before it sends anything, and checks all that it gets here.
  const activate = (e: FormEvent) => {
    e.preventDefault();
    if (!ready) return;
    submit.current!.focus(); // the fields are about to let go of the keyboard
    setBusy(true);
    hold(true);
    changed();
    setAnswer(null);
    service.ActivateRole(vault, role.handle, minutes, why).then(
      (got) => {
        setBusy(false);
        if (!got) return hold(false); // the user has said no
        if (got.outcome !== Outcome.Active && got.refusal !== Refusal.AlreadyActive) return setAnswer({ got, role, minutes, why });
        active(got.message, opens(role), role.values);
      },
      (e) => {
        setBusy(false);
        // What Go refuses comes with its reason. Anything else is no answer of Go's, so nobody knows whether it has
        // sent the request.
        const p = (e as { cause?: unknown } | undefined)?.cause ? problem(e) : { ...problem(e), reason: Reason.Unsure };
        if (unknown(p)) {
          setAgain("asked");
          return found.reload();
        }
        setTrouble(p);
        if (p.reason === Reason.Unsure) unsure.current = true;
      },
    );
  };
  const leave = () => {
    if (busy) return;
    if (unsure.current) active(); // only the vault knows
    close();
  };
  return (
    <Dialog title={`Activate a role for ${vault}`} close={leave} stay={busy}>
      <p>A role stays active for the time that you choose, and Strongroom cannot end it before then. It asks you once more before it asks Azure for the role.</p>
      <form onSubmit={activate}>
        <fieldset disabled={!open}>
          <fieldset role="radiogroup" aria-labelledby={label} className="roles">
            <legend id={label}>Role</legend>
            {roles.map((r) => (
              <label key={r.handle}>
                <input
                  type="radio"
                  name={label}
                  checked={r === role}
                  onChange={() => {
                    want(r);
                    changed();
                  }}
                />
                <bdi>{r.name}</bdi>{" "}
                <small>
                  Active on <bdi>{r.where}</bdi>
                  {r.place !== Place.InVault && ", not only on this vault"}.{limits(r)}
                  {date(r.until) && ` You can activate it until ${date(r.until)}.`}
                </small>
              </label>
            ))}
          </fieldset>
          <Field label="Active for" hint={tooLong && said.message}>
            {(field) => (
              <span className="select">
                <select
                  {...field}
                  ref={time}
                  value={minutes}
                  onChange={(e) => {
                    setMinutes(Number(e.target.value));
                    changed();
                  }}
                >
                  {times.map((m) => (
                    <option key={m} value={m}>
                      {span(m)}
                    </option>
                  ))}
                </select>
                <Icon.Chevron />
              </span>
            )}
          </Field>
          <Field label="Reason, which Azure keeps with the activation" hint={noReason ? said.message : "Not every role wants one."}>
            {(field) => (
              <input
                {...field}
                {...typed}
                ref={reason}
                maxLength={500}
                value={why}
                onChange={(e) => {
                  setWhy(e.target.value);
                  changed();
                }}
              />
            )}
          </Field>
        </fieldset>
        {found.value?.problem && <p className="hint">{capital(found.value.problem.message)}</p>}
        {/* The dialog can be longer than the window, and its buttons stay in view over what comes here. */}
        {trouble && (
          <div ref={reveal}>
            <Trouble problem={trouble} says={says(trouble, values)} />
          </div>
        )}
        {found.problem && (
          <div ref={reveal}>
            <Trouble
              problem={found.problem}
              says={found.problem.reason === Reason.Throttled ? slow : undefined}
              retry={() => {
                submit.current!.focus(); // this button goes away with what it is about, and would take the keyboard along
                found.reload();
              }}
            />
          </div>
        )}
        <div role="status" className="outcome">
          {/* Whenever the roles are read, and not only if this dialog has asked for it: there is nothing to choose
              until Go has answered. */}
          {found.busy || again === "asked" ? (
            <p key="looking" ref={reveal}>
              Looking for the roles again…
            </p>
          ) : found.value && !role ? (
            // Go has found none, or Azure does not list the vault. Where Go has not looked, the dialog says why.
            <p key={unasked ?? "none"} ref={reveal}>
              {unasked ?? `There is no role to activate for ${values ? `the values in ${vault}` : vault} any more.`}
            </p>
          ) : again && role ? (
            <p key="looked" ref={reveal}>
              Strongroom has looked for the roles again, because it did not know this one any more. Check which one is chosen, then activate it.
            </p>
          ) : (
            moved && (
              <p key="moved" ref={reveal}>
                The role that was chosen is not offered any more. Check which one is chosen, then activate it.
              </p>
            )
          )}
          {said && !tooLong && !noReason && <p ref={reveal}>{(values && pending[said.outcome]) || said.message}</p>}
        </div>
        <div className="buttons">
          {!sent && (
            <button type="button" aria-disabled={busy} onClick={leave}>
              Cancel
            </button>
          )}
          {/* Enter presses again and again while it is held. Whoever holds it to send would send again as soon as
              an answer is there, and take away what that answer was. Tab still leads on. */}
          <button ref={submit} className={sent ? undefined : "primary"} aria-disabled={!ready} onKeyDown={(e) => e.repeat && e.key !== "Tab" && e.preventDefault()}>
            {busy ? "Activating…" : "Activate…"}
          </button>
          {/* It takes the keyboard when Azure has answered. A key that is held would close what nobody has read yet. */}
          {sent && (
            <button ref={done} type="button" className="primary" onKeyDown={(e) => e.repeat && e.key !== "Tab" && e.preventDefault()} onClick={leave}>
              Done
            </button>
          )}
        </div>
      </form>
    </Dialog>
  );
}
