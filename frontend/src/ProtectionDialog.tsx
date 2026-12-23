import { useContext, useEffect, useRef, useState } from "react";
import { Kind, problem, Reach, Reason, service, Setting, type Problem, type Protection } from "./api";
import { AppContext } from "./context";
import { Dialog } from "./Dialog";
import { useCalls, useLoad } from "./hooks";
import * as Icon from "./icons";
import { Trouble } from "./Trouble";

/** Part is one thing that protects a vault. Without good, Strongroom does not know what to make of it. */
type Part = { title: string; text: string; good?: boolean; topic?: string; about?: string };

const some = (n: number, one: string, many: string) => `${n || "no"} ${n > 1 ? many : one}`;

/** parts says what Azure has said, and names Microsoft's advice where the vault is set up otherwise. */
function parts(p: Protection): Part[] {
  const trusted = p.trusted ? ", and so do the Microsoft services that Azure trusts." : ".";
  const unknown = { text: "Azure says something about this that Strongroom does not know." };
  const network: Omit<Part, "title"> =
    {
      [Reach.Internet]: { text: "The whole internet can reach it. Only the sign-in and the rights that Azure checks keep others out.", good: false, topic: "network", about: "the network" },
      // A firewall does not hold up what comes through a private endpoint.
      [Reach.Chosen]: {
        text: `Its firewall lets in what it lists: ${some(p.addresses, "rule for addresses", "rules for addresses")} and ${some(p.subnets, "subnet", "subnets")}. Private endpoints get in as well${trusted}`,
        good: true,
      },
      [Reach.Private]: { text: `It takes nothing from the internet. ${p.trusted ? `Private endpoints reach it${trusted}` : "Only private endpoints reach it."}`, good: true },
      [Reach.Perimeter]: { text: "A network security perimeter says what reaches it. Strongroom does not read its rules." },
      [Reach.$zero]: unknown,
    }[p.reach] ?? unknown;
  const deleted: Omit<Part, "title"> =
    p.softDelete === Setting.On
      ? { text: `What is deleted can be brought back for ${p.days} ${p.days === 1 ? "day" : "days"}.`, good: true }
      : p.softDelete === Setting.Off
        ? { text: "What is deleted is gone at once, unless somebody has a backup of it.", good: false, topic: "softDelete", about: "deleted items" }
        : { text: "Azure does not say whether what is deleted can be brought back." };
  const purging = {
    [Setting.On]: "Whoever has the right can purge what is deleted at once. Purge protection would keep it for all of its days.",
    [Setting.Off]: "There is nothing to keep from a purge without soft delete.",
    [Setting.Unsaid]: "Purge protection is off. With it, nobody could purge what is deleted before its days are over.",
  }[p.softDelete];
  return [
    { title: "Deleted items", ...deleted },
    p.purgeProtection ? { title: "Purging", text: "Nobody can purge what is deleted before its days are over.", good: true } : { title: "Purging", text: purging, good: false, topic: "purgeProtection", about: "purging" },
    p.roles
      ? { title: "Who gets in", text: "Azure roles say who may read and change what is in it.", good: true }
      : { title: "Who gets in", text: "Access policies say who may read and change what is in it. Whoever may change the vault's settings can give themselves access to what is in it.", good: false, topic: "roles", about: "who gets in" },
    { title: "Network", ...network },
  ];
}

/** says is what a problem means here. Azure's management answers, not the vault, so nothing is said that only the vault could say. */
const says = (p: Problem) =>
  ({
    [Reason.NotAllowed]: { title: "You may not read how this vault is set up", text: "That takes a role such as Reader on the vault. What you may do with what is in it is another matter." },
    [Reason.Throttled]: { title: "Azure asks you to slow down", text: "Azure is getting too many requests. Wait a few seconds, then try again." },
    [Reason.NotFound]: { title: "Azure does not know this vault any more", text: "Somebody may have deleted or moved it." },
  })[p.reason as string];

/** ProtectionDialog says how a vault is set up. It changes none of it. */
export function ProtectionDialog({ vault, close }: { vault: string; close: () => void }) {
  const { session } = useContext(AppContext);
  const read = useLoad("protection", () => service.Protection(vault), { again: `${session.connection}` });
  const [failed, setFailed] = useState<Problem | null>(null); // a page that did not open
  const portal = useCalls(); // Go can wait for Azure's list of vaults before it knows where the vault is in the portal
  const shut = useRef<HTMLButtonElement>(null);
  // Not on the button before it, where Return would open a browser.
  useEffect(() => shut.current!.focus(), []);
  useEffect(() => {
    if (document.activeElement === document.body) shut.current!.focus(); // what the keyboard was on has gone
  }, [read.busy]);
  const leave = (call: PromiseLike<void>) => {
    setFailed(null);
    call.then(null, (e) => setFailed(problem(e)));
  };
  return (
    <Dialog title={`How ${vault} is protected`} close={close}>
      {read.busy ? <p className="hint">Asking Azure…</p> : read.problem && <Trouble problem={read.problem} says={says(read.problem)} retry={read.reload} />}
      {read.value && (
        <ul className="protection">
          {parts(read.value).map(({ title, text, good, topic, about }) => (
            <li key={title} data-state={good ? "good" : good === false ? "advice" : "unknown"}>
              {good ? <Icon.Check /> : good === false ? <Icon.Warning /> : <Icon.Unknown />}
              <div>
                <b>{title}</b>
                <span>{text}</span>
                {topic && (
                  <button aria-label={`What Microsoft advises on ${about}`} onClick={() => leave(service.OpenAdvice(topic))}>
                    What Microsoft advises
                  </button>
                )}
              </div>
            </li>
          ))}
        </ul>
      )}
      {failed && <Trouble problem={failed} />}
      <p className="hint">A check means that the setting is as Microsoft advises. Strongroom does not look at who holds a role or how wide a rule is, and it changes none of this.</p>
      <div className="buttons">
        <button aria-busy={portal.busy} onClick={() => leave(portal.during(service.OpenPortal(vault, Kind.$zero, "")))}>
          Open in the Azure portal
        </button>
        <button ref={shut} onClick={close}>
          Close
        </button>
      </div>
    </Dialog>
  );
}
