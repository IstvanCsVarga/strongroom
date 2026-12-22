import { useContext } from "react";
import { Kind, Reason, type Problem } from "./api";
import { AppContext, type App } from "./context";
import { tenantName } from "./format";
import * as Icon from "./icons";

export type Action = { label: string; run: () => void };
type Help = { title: string; text: string; action?: Action };

/** roleFor is what it takes to see things of a kind. */
export const roleFor = (kind: Kind) => (kind === Kind.Key || kind === Kind.Certificate ? "Key Vault Reader" : "Key Vault Secrets User, or Key Vault Reader if you only need the names");

/** Change is what was to happen to a secret, or to one of several, or the making of a key or a certificate, the import of a certificate, or a new version of a key. */
type Change = "save" | "import" | "copy" | "delete" | "delete several" | "switch several" | "recover" | "purge" | "restore" | "make" | "renew";

/** officer is the role that it takes to change, bring back and purge things of a kind. */
const officer = (kind: Kind) => (kind === Kind.Key ? "Key Vault Crypto Officer" : kind === Kind.Certificate ? "Key Vault Certificates Officer" : "Key Vault Secrets Officer");
export const plural = (kind: Kind) => (kind === Kind.Key ? "keys" : kind === Kind.Certificate ? "certificates" : "secrets");

/** help says what a problem means, also for a change to something of a kind, and what the user can do about it. name is that of the thing. */
export function help(p: Problem, vault: string, app: App, change?: Change, role = roleFor(Kind.Secret), kind = Kind.Secret, name = ""): Help {
  const signIn = (label: string) => ({ label, run: () => app.signIn(p.signIn) });
  const what = kind === Kind.Key || kind === Kind.Certificate ? kind : "secret";
  switch (p.reason) {
    case Reason.NoRole:
      if (change === "copy")
        return {
          title: "You may not copy this",
          text: `${vault || "One of the two vaults"} uses Azure roles, and none of yours allows this. It takes the role Key Vault Secrets User in the vault that the secrets come from, and Key Vault Secrets Officer in the one that they go to.`,
        };
      if (change)
        return {
          title: change === "purge" ? "You may not purge here" : `You may not change ${plural(kind)} here`,
          text: `The vault uses Azure roles, and none of yours allows this. Ask someone who manages it for the role ${officer(kind)}.`,
        };
      return {
        title: "You don't have access to this",
        text: `The vault uses Azure roles, and none of yours allows this. Ask someone who manages it for the role ${role}. A new role can take ten minutes to work.`,
      };
    case Reason.NoPolicy:
      if (change === "copy")
        return {
          title: "You may not copy this",
          text: `${vault || "One of the two vaults"} uses access policies, and they do not allow you this. It takes the permissions List and Get in the vault that the secrets come from, and List and Set in the one that they go to.`,
        };
      if (change)
        return {
          title: change === "purge" ? "You may not purge here" : `You may not change ${plural(kind)} here`,
          // A deletion and the making of a key or of a version of one also need what Go reads before it sends them, and
          // somebody may only lack that. Before a deletion Go lists the versions of the thing, and reads a certificate
          // itself as well. Before it makes a key it lists the versions of the name, and before a version it reads the key.
          // Before Azure makes or imports a certificate, Go lists the versions of the name as well.
          text: `The vault uses access policies, and they do not allow you this. Ask someone who manages it for the ${{ save: "permission Set", import: kind === Kind.Certificate ? "permissions List and Import" : "permission Set", delete: kind === Kind.Certificate ? "permissions List, Get and Delete" : "permissions List and Delete", "delete several": "permission Delete", "switch several": "permission Set", recover: "permission Recover", purge: "permission Purge", restore: "permissions Get and Set", make: "permissions List and Create", renew: "permissions Get and Create" }[change]}${what === "secret" ? "" : ` for ${plural(kind)}`}.`,
        };
      return {
        title: "You don't have access to this",
        text: "The vault uses access policies, and they do not allow you this. Ask someone who manages it for the permissions Get and List.",
      };
    case Reason.Firewall:
      return {
        title: "The vault's firewall keeps you out",
        text: `It does not accept ${p.address ? `your address, ${p.address}` : "the address you connect from"}. Connect through a network that it accepts, or ask for your address to be added.`,
      };
    case Reason.PrivateOnly:
      return {
        title: "This vault only takes private connections",
        text: "Connect to your company's network or VPN, then try again.",
      };
    case Reason.WrongTenant: {
      const tenant = app.tenants.value?.find((t) => t.id === p.tenant);
      return {
        title: `This vault belongs to ${tenant ? tenantName(tenant) : "another tenant"}`,
        text: p.signIn
          ? "That tenant wants you to sign in once. You stay in the tenant that you are in now."
          : "Change to that tenant at the bottom left, then open the vault again.",
        action: p.signIn ? signIn("Sign in there") : undefined,
      };
    }
    case Reason.Unsure:
      return {
        title: "It is not clear whether that worked",
        // A proxy can pass a change on and keep what Azure says about it.
        text:
          (p.intercepted ? "Something on your network answered instead of Azure. " : "") +
          (change
            ? {
                save: "The secret may have been saved. Cancel to see what the vault has now, or try again.",
                import:
                  kind === Kind.Certificate
                    ? "The certificate may have been imported. Strongroom reads the vault again to see whether it is there."
                    : "The secret may have been created. To make sure and to go on, import the file once more: what is there by then stays as it is.",
                copy: `The secret may have been created in ${vault || "the other vault"}. To make sure and to go on, copy once more: what is there by then stays as it is.`,
                delete: `The ${what} may be gone. If it is still in the list in a minute, try again.`,
                "delete several": "That secret may be gone. Strongroom does not try again by itself. If it is still in the list in a minute, delete it again.",
                "switch several": "That secret may be switched by now. Strongroom does not try again by itself: the list shows whether it is.",
                recover: `The ${what} may be back. Close this to see what the vault has now, or try again.`,
                purge: `The ${what} may be purged. If it is still in the list in a minute, try again.`,
                restore: "A copy of this version may be the current one by now. Look at the versions before you try again.",
                make: `The ${what} may have been created. Strongroom reads the vault again to see whether it is there.`,
                renew: "The key may have a new version by now. Look at its versions before you try again.",
              }[change]
            : p.address
              ? // Go names the address after a rule for it went to a firewall. That goes as a whole, made from the rules that it had a moment before.
                `The firewall may have a rule for ${p.address} by now. The vault's networking in the Azure portal shows which rules it has: look at them before you try again.`
              : "Azure may have made the change, or a part of it. You can safely try again."),
      };
    case Reason.Unreachable:
      return {
        title: vault ? `No answer from ${vault}` : "No answer from Azure",
        text: vault
          ? "Check your connection and the vault's name. A vault that was deleted, or that only a private network knows, looks the same."
          : "Check your connection, then try again.",
      };
    case Reason.Intercepted:
      return {
        title: "Something on your network answers instead of Azure",
        text: "That is often a proxy, or a network that wants you to sign in first. Open any page in your browser to find out.",
      };
    case Reason.NotFound:
      return {
        title: "It is not there any more",
        text:
          change === "recover"
            ? "Somebody may have brought it back. Close this to see what the vault has now."
            : change === "purge"
              ? "Somebody may have purged it or brought it back. The list shows what Azure still keeps."
              : "Somebody may have deleted it. Refresh the vault to see what is left.",
      };
    case Reason.Exists:
      // Go says which key or certificate has the name, and what to do about that one. It can be the key of a certificate.
      if (kind !== Kind.Secret) return { title: `There is a ${kind} with this name already`, text: `${sentence(p.message, vault, name)}.` };
      return {
        title: "There is a secret with this name already",
        text: "Choose another name. To change the one that is there, open it and add a version.",
      };
    case Reason.Deleted:
      // Azure does not say of what kind: a deleted certificate keeps the name of its secret, too.
      return {
        title: "Something deleted has this name",
        text: "Azure keeps the name for as long as that one can come back. Choose another name, or cancel and bring it back under Deleted items.",
      };
    case Reason.NotAllowed:
      return {
        title: "You may not change who can use this vault",
        text: "That takes a role such as Owner. Ask someone who manages the vault.",
      };
    case Reason.Disabled:
      return { title: "This version is disabled", text: `Azure only gives out values that are enabled.${change === "restore" ? " To bring this one back, enable it first, with Edit. You can switch it off again afterwards." : ""}` };
    case Reason.Throttled:
      return { title: "Azure asks you to slow down", text: "The vault is getting too many requests. Wait a few seconds, then try again." };
    case Reason.SignIn:
      return { title: "Azure wants you to sign in", text: capital(p.message), action: signIn("Sign in") };
    case Reason.NoCLI:
      return { title: "The Azure CLI is not installed", text: "You can sign in with your browser instead.", action: signIn("Sign in with your browser") };
    case Reason.OtherUser:
      return {
        title: "The Azure CLI has changed to another account",
        text: `${capital(p.message)}. Continue with that account, or change back with "az login".`,
        action: { label: app.askingCLI ? "Asking the Azure CLI…" : "Continue with that account", run: app.takeCLI },
      };
    default:
      return { title: "That did not work", text: sentence(p.message, vault, name) };
  }
}

export const capital = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

/**
 * sentence is what Go has said, with a capital letter to begin with. Go begins with a small letter, or with the
 * name of the vault or of the thing that it is about. A name is spelled as it is, also there.
 */
const sentence = (said: string, ...names: string[]) => (names.some((name) => name && said.startsWith(`${name} `)) ? said : capital(said));

type TroubleProps = {
  problem: Problem;
  vault?: string;
  change?: Change;
  /** role is the one that it takes, if not the one for secrets. */
  role?: string;
  /** kind is what a change was about, if not a secret. */
  kind?: Kind;
  /** name is that of the thing that a change was about. Go can begin what it says with it. */
  name?: string;
  /** fix is something that Strongroom can do about it here. */
  fix?: Action;
  /** first is something else that the user can do about it here, which comes before the rest, and a sentence that says what it is. */
  first?: Action & { text: string };
  retry?: () => void;
  /** says is what the problem means where it happened, if that is not what it usually means. */
  says?: Pick<Help, "title" | "text">;
};

/** Closed is what a vault has for a value that it refuses for lack of a role: a role to activate, or what the refusal means while one is on its way. */
export type Closed = Pick<TroubleProps, "first" | "says">;

export function Trouble({ problem, vault = "", change, role, kind, name, fix, first, retry, says }: TroubleProps) {
  const { title, text, action = fix } = { ...help(problem, vault, useContext(AppContext), change, role, kind, name), ...says };
  return (
    <div className="trouble" role="alert">
      <Icon.Warning />
      <div>
        <strong>{title}</strong>
        <p>
          {text}
          {fix && " If you manage it yourself, you can do that here."}
        </p>
        {first && <p>{first.text}</p>}
        {(first || action || retry) && (
          <div className="buttons">
            {first && (
              <button type="button" className="primary" onClick={first.run}>
                {first.label}
              </button>
            )}
            {action && (
              <button type="button" className={first ? undefined : "primary"} onClick={action.run}>
                {action.label}
              </button>
            )}
            {retry && (
              <button type="button" onClick={retry}>
                Try again
              </button>
            )}
          </div>
        )}
        {problem.message && !text.includes(sentence(problem.message, vault, name ?? "")) && (
          <details>
            <summary>Details</summary>
            <pre>{problem.message}</pre>
          </details>
        )}
      </div>
    </div>
  );
}

/** Notice is a line at the top that stays until it is dismissed. */
export function Notice({ text, problem, retry, close }: { text?: string; problem?: Problem; retry?: () => void; close: () => void }) {
  return (
    <div className="notice">
      {problem ? <Trouble problem={problem} retry={retry} /> : <p role="status">{capital(text!)}</p>}
      <button className="quiet" aria-label="Dismiss" title="Dismiss" onClick={close}>
        <Icon.Close />
      </button>
    </div>
  );
}
