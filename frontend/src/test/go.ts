// The Go side of the window, made up: a company with a few vaults.
import { vi, type Mock } from "vitest";
import { Verdict, type Compared } from "../../bindings/github.com/IstvanCsVarga/strongroom/internal/app/models";
import type * as Real from "../../bindings/github.com/IstvanCsVarga/strongroom/internal/app/service";
import { Method } from "../../bindings/github.com/IstvanCsVarga/strongroom/internal/auth/models";
import { Kind, Making, Place, Reach, Reason, Setting } from "../../bindings/github.com/IstvanCsVarga/strongroom/internal/azure/models";
import type { EligibleRole, Item, Look, Problem, State, Vault } from "../api"; // api itself needs this file

type Service = {
  [Name in keyof typeof Real]: (...args: Parameters<(typeof Real)[Name]>) => Promise<Awaited<ReturnType<(typeof Real)[Name]>>>;
};

export const contoso = "11111111-1111-1111-1111-111111111111";
export const fabrikam = "22222222-2222-2222-2222-222222222222";

export const ada: State = { connection: 0, signedIn: true, method: Method.MethodCLI, account: "ada@contoso.com", tenant: contoso, problem: null };
export const nobody: State = { connection: 0, signedIn: false, method: Method.$zero, account: "", tenant: "", problem: null };

/** next is a state after all others so far, as Go numbers them. */
let connection = 0;
export const next = (s: State): State => ({ ...s, connection: ++connection });

export const vault = (name: string, subscription: string): Vault => ({
  id: name, name, subscription, subscriptionId: subscription, resourceGroup: `rg-${name}`, location: "westeurope",
});

const day = 24 * 60 * 60 * 1000;
export const days = (n: number) => new Date(Date.now() + n * day).toISOString();

export const item = (kind: Kind, name: string, more: Partial<Item> = {}): Item => ({
  kind, name, version: "", enabled: true, created: days(-300), updated: days(-40), expires: null, notBefore: null,
  contentType: "", tags: null, managed: false, ...more,
});

/** role is one that somebody may activate for a time, and that opens all of a vault, with the values of its secrets. Go makes up what stands for it. */
export const role = (name: string, more: Partial<EligibleRole> = {}): EligibleRole => ({
  handle: `handle of ${name}`, name, place: Place.InVault, where: "this vault", reads: [Kind.Secret, Kind.Key, Kind.Certificate], values: true, until: null, ...more,
});

/** trouble is how Go's errors arrive: as the cause of an Error. */
export const trouble = (reason: Reason, more: Partial<Problem> = {}) => {
  const p: Problem = { reason, message: `azure says ${reason}`, address: "", public: false, tenant: "", signIn: "", intercepted: false, ...more };
  return new Error(p.message, { cause: p });
};

/** contents are the vaults' items and values. Tests change them at will. */
export let contents: Record<string, Item[]>;
/** looked is what Go knows of its look into all vaults. Tests change that, too. */
export let looked: Look;
export const value = (name: string) => `value of ${name}`;

/** compared puts the secrets of two vaults together by name, as Go does from their lists. */
const compared = (one: string, other: string): Compared[] => {
  const secrets = (vault: string) => (contents[vault] ?? []).filter((i) => i.kind === Kind.Secret);
  const names = [...new Set([...secrets(one), ...secrets(other)].map((i) => i.name))].sort();
  return names.map((name) => {
    const [a, b] = [one, other].map((vault) => secrets(vault).find((i) => i.name === name) ?? null);
    const differ = (what: (i: Item) => unknown) => !!a && !!b && JSON.stringify(what(a)) !== JSON.stringify(what(b));
    const differs = { expires: differ((i) => i.expires), enabled: differ((i) => i.enabled), contentType: differ((i) => i.contentType), tags: differ((i) => i.tags) };
    return { name, one: a, other: b, differs, values: Verdict.$zero };
  });
};

const company: Service = {
  Settings: async () => ({ theme: "system", clipboardSeconds: 30, pins: [], columns: ["expires", "updated"], appId: "", appTenant: "", updates: "tell", canInstall: true, fromStore: false, version: "2.0.0", demo: false, notice: "", folded: {}, paneWidths: {}, columnWidths: {}, rules: { app: false, updates: "", clipboardSeconds: 0, noFiles: false, unclear: "" } }),
  Start: async () => next(ada),
  SignIn: async () => next(ada),
  UseCLI: async () => next(ada),
  SignOut: async () => next(nobody),
  Stay: async () => ({ ...ada, connection }),
  SwitchTenant: async (id) => next({ ...ada, tenant: id }),
  Tenants: async () => [
    { id: contoso, name: "Contoso", domain: "contoso.com" },
    { id: fabrikam, name: "Fabrikam", domain: "fabrikam.com" },
  ],
  SetTheme: async () => {},
  SetClipboardSeconds: async () => {},
  SetPinned: async () => {},
  SetFolded: async () => {},
  SetPaneWidth: async () => {},
  SetColumns: async () => {},
  SetColumnWidth: async () => {},
  SetUpdates: async () => {},
  SetApp: async () => true,
  Update: async () => ({ version: "", ready: false, tried: false, problem: null }),
  LookForUpdate: async () => ({ version: "", ready: false, tried: false, problem: null }),
  ShowUpdate: async () => {},
  InstallUpdate: async () => {},
  Restart: async () => {},
  Vaults: async () => [vault("payments-prod", "Production"), vault("web-prod", "Production"), vault("sandbox", "Development")],
  FindVaults: async (query) => ["payments-prod", "web-prod", "sandbox"].filter((name) => name.includes(query.toLowerCase())),
  AllowVault: async () => true,
  GrantAccess: async () => true,
  AllowAddress: async () => true,
  // Nothing to activate, and whoever asks all the same says no.
  EligibleRoles: async () => ({ roles: [], problem: null }),
  ActivateRole: async () => null,
  // And whoever asks for an access policy says no as well.
  AllowMe: async () => null,
  Items: async (name, kind) => ({ items: (contents[name] ?? []).filter((i) => i.kind === kind), next: "" }),
  FindItems: async (name, query) => (contents[name] ?? []).filter((i) => i.name.includes(query.toLowerCase())).map((i) => `${i.kind}/${i.name}`),
  // Azure lists three vaults. They answer at once, and none refuses.
  LookInside: async (told) => {
    if (told === 3) Object.assign(looked, { running: false, asked: 3, vaults: 3, at: new Date().toISOString(), refused: null });
    return 3;
  },
  Looked: async () => ({ ...looked }),
  // Only what the vaults hold that were asked so far.
  FindInside: async (query) => {
    const all = Object.entries(contents).slice(0, looked.asked).flatMap(([vault, items]) => items.map(({ kind, name, expires, enabled }) => ({ vault, kind, name, expires, enabled })));
    const items = all.filter((i) => i.name.includes(query.toLowerCase()));
    return { items, total: items.length };
  },
  Versions: async (name, kind, itemName) => {
    const found = contents[name].find((i) => i.kind === kind && i.name === itemName)!;
    return [
      { ...found, version: "2".repeat(32) },
      { ...found, version: "1".repeat(32), created: days(-400), enabled: true },
    ];
  },
  Reveal: async (_, name, version) => value(name) + (version ? ` at ${version.slice(0, 4)}` : ""),
  Copy: async () => 30,
  CopyAddress: async () => {},
  CopyName: async () => {},
  OnClipboard: async () => true,
  ClearClipboard: async () => {},
  KeyDetails: async () => ({ type: "RSA", operations: ["sign", "verify"], publicKey: "-----BEGIN PUBLIC KEY-----\n" }),
  CertificateDetails: async () => ({
    subject: "CN=pay.contoso.example", issuer: "CN=Contoso CA", names: ["pay.contoso.example"], serial: "0a1b", thumbprint: "c0ffee",
    notBefore: days(-30), notAfter: days(25), contentType: "application/x-pkcs12", exportable: true, pem: "-----BEGIN CERTIFICATE-----\n",
  }),
  SaveSecret: async (_, name, _value, _from, p) => item(Kind.Secret, name, { ...p, version: "3".repeat(32), created: days(0), updated: days(0) }),
  SaveProperties: async (vault, name, version, _from, to) => ({ ...contents[vault].find((i) => i.kind === Kind.Secret && i.name === name)!, ...to, version, updated: days(0) }),
  MakeCurrent: async (vault, name) => {
    const made = { ...contents[vault].find((i) => i.kind === Kind.Secret && i.name === name)!, created: days(0), updated: days(0) };
    contents[vault] = contents[vault].map((i) => (i.kind === Kind.Secret && i.name === name ? made : i));
    return { ...made, version: "3".repeat(32) };
  },
  DeleteSecret: async (vault, name) => {
    contents[vault] = contents[vault].filter((i) => i.kind !== Kind.Secret || i.name !== name);
    return true;
  },
  DeletedSecrets: async () => [
    { name: "old-login", deleted: days(-3), until: days(87), protected: false },
    { name: "older-login", deleted: days(-80), until: null, protected: false },
  ],
  RecoverSecret: async (vault, name) => {
    contents[vault] = [...contents[vault], item(Kind.Secret, name)];
    return true;
  },
  PurgeSecret: async () => true,
  DeletedKeys: async () => [],
  DeletedCertificates: async () => [],
  RecoverKey: async (vault, name) => {
    contents[vault] = [...contents[vault], item(Kind.Key, name)];
    return true;
  },
  RecoverCertificate: async (vault, name) => {
    contents[vault] = [...contents[vault], item(Kind.Certificate, name)];
    return true;
  },
  PurgeKey: async () => true,
  PurgeCertificate: async () => true,
  DeleteKey: async (vault, name) => {
    contents[vault] = contents[vault].filter((i) => i.kind !== Kind.Key || i.name !== name);
    return true;
  },
  // A certificate goes with its key and its secret.
  DeleteCertificate: async (vault, name) => {
    contents[vault] = contents[vault].filter((i) => i.name !== name || (i.kind !== Kind.Certificate && !i.managed));
    return true;
  },
  CreateKey: async (vault, { name, expires }) => {
    const made = item(Kind.Key, name, { expires, version: "3".repeat(32), created: days(0), updated: days(0) });
    contents[vault] = [...contents[vault], made];
    return made;
  },
  NewKeyVersion: async (vault, name) => {
    const made = { ...contents[vault].find((i) => i.kind === Kind.Key && i.name === name)!, created: days(0), updated: days(0) };
    contents[vault] = contents[vault].map((i) => (i.kind === Kind.Key && i.name === name ? made : i));
    return { ...made, version: "3".repeat(32) };
  },
  // The made-up Azure makes a certificate at once, and Go says so in its own words.
  CreateCertificate: async (vault, { name }) => {
    const made = item(Kind.Certificate, name, { version: "3".repeat(32), created: days(0), updated: days(0) });
    contents[vault] = [...contents[vault], made];
    return { outcome: Making.Made, item: made, message: `Azure has made the certificate ${name}.` };
  },
  // Whoever is asked for a file chooses one that needs a password, and every password opens it.
  ChooseCertificateFile: async () => ({ file: "tls.pfx", kind: "pfx", needsPassword: true }),
  ImportCertificate: async (vault, name) => {
    const made = item(Kind.Certificate, name, { version: "3".repeat(32), created: days(0), updated: days(0) });
    contents[vault] = [...contents[vault], made];
    return made;
  },
  ImportSecrets: async (vault) => {
    const created = ["smtp-login", "smtp-password"];
    contents[vault] = [...contents[vault], ...created.map((name) => item(Kind.Secret, name))];
    return { created, skipped: [], deleted: [], rest: [], failed: "", problem: null };
  },
  ExportSecrets: async (vault, names) => ({ file: `${vault}.csv`, saved: names!.length, left: null, formulas: 0, refused: "" }),
  // The other vault takes what it does not have.
  CopySecrets: async (_from, names, to, as) => {
    const [created, skipped] = [false, true].map((there) => (as ? [as] : names!).filter((name) => contents[to].some((i) => i.kind === Kind.Secret && i.name === name) === there));
    contents[to] = [...contents[to], ...created.map((name) => item(Kind.Secret, name))];
    return { created, skipped, deleted: null, left: null, missing: null, rest: null, failed: "", vault: "", problem: null };
  },
  // The made-up vaults delete and switch every secret that is named.
  DeleteSecrets: async (vault, names) => {
    contents[vault] = contents[vault].filter((i) => i.kind !== Kind.Secret || !names!.includes(i.name));
    return { done: names, already: null, managed: null, unkept: null, meanwhile: null, tied: null, missing: null, rest: null, failed: "", problem: null };
  },
  EnableSecrets: async (vault, names, enabled) => {
    contents[vault] = contents[vault].map((i) => (i.kind === Kind.Secret && names!.includes(i.name) ? { ...i, enabled } : i));
    return { done: names, already: null, managed: null, unkept: null, meanwhile: null, tied: null, missing: null, rest: null, failed: "", problem: null };
  },
  Creating: async () => ({ done: 0, of: 0 }),
  Compare: async (one, other) => ({ rows: compared(one, other), failed: "", vault: "", problem: null }),
  // The made-up vaults have the same value for the same name, and say yes to every question.
  CompareValues: async (one, other) => {
    const told = ({ one, other }: Compared) => (!one || !other ? Verdict.$zero : one.managed || other.managed ? Verdict.Private : one.enabled && other.enabled ? Verdict.Same : Verdict.Off);
    return { rows: compared(one, other).map((r) => ({ ...r, values: told(r) })), failed: "", vault: "", problem: null };
  },
  Comparing: async () => ({ done: 0, of: 0 }),
  StopCreating: async () => {},
  ExportKey: async (_, name) => ({ file: `${name}.pem`, seconds: 0 }),
  ExportCertificate: async (_, name, _version, withKey) => ({ file: name + (withKey ? ".pfx" : ".crt"), seconds: withKey ? 30 : 0 }),
  CopyPassword: async () => 30,
  OpenPortal: async () => {},
  OpenTerminal: async () => ["KEY_VAULT_NAME", "AZURE_SUBSCRIPTION_ID", "AZURE_TENANT_ID"],
  Protection: async () => ({ softDelete: Setting.On, days: 90, purgeProtection: true, roles: true, reach: Reach.Private, addresses: 0, subnets: 0, trusted: false }),
  OpenAdvice: async () => {},
};

/** go records every call. Change one answer with go.Vaults.mockRejectedValue() and so on. */
export const go = Object.fromEntries(Object.keys(company).map((name) => [name, vi.fn()])) as unknown as {
  [Name in keyof Service]: Mock<Service[Name]>;
};

/** cancelled lists the calls that the window has given up on. */
export const cancelled: string[] = [];

export function reset() {
  cancelled.length = 0;
  looked = { running: false, asked: 0, vaults: 0, at: null, refused: null };
  contents = {
    "payments-prod": [
      item(Kind.Secret, "db-password"),
      item(Kind.Secret, "api-token", { expires: days(9), tags: { owner: "payments" } }),
      item(Kind.Secret, "old-token", { enabled: false }),
      item(Kind.Key, "signing"),
      item(Kind.Certificate, "pay"),
    ],
    "web-prod": [item(Kind.Secret, "cookie-key")],
    sandbox: [],
  };
  for (const name of Object.keys(company) as (keyof Service)[]) {
    (go[name] as Mock).mockReset().mockImplementation(company[name]);
  }
}

/** wails calls go the way the generated bindings do. */
export const wails = Object.fromEntries(
  Object.keys(company).map((name) => [
    name,
    (...args: unknown[]) => {
      const answer = (go[name as keyof Service] as Mock)(...args) as Promise<unknown>;
      return Object.assign(answer, {
        cancelOn: (signal: AbortSignal) =>
          new Promise((resolve, reject) => {
            const give = () => {
              cancelled.push(name);
              reject(new Error("cancelled"));
            };
            signal.addEventListener("abort", give);
            const settled = () => signal.removeEventListener("abort", give);
            answer.then(resolve, reject).then(settled);
          }),
      });
    },
  ]),
);
