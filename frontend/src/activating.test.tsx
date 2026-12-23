import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createElement, useState } from "react";
import { expect, onTestFinished, test, vi } from "vitest";
import { ActivateDialog } from "./ActivateDialog";
import { Kind, Outcome, Place, Reason, Refusal, type Activation, type Eligibility, type EligibleRole, type Problem } from "./api";
import { AppContext, type App } from "./context";
import { date } from "./format";
import { ada, cancelled, contents, days, go, item, next, role, trouble, vault } from "./test/go";
import { later, open, start } from "./test/setup";

// Two roles as Go hands them out: what stands for each is made up there, and says nothing about the role.
// The first one opens the secrets of a vault, the second one all of it.
const narrow = role("Key Vault Secrets User", { handle: "Zk3vQ7", place: Place.InGroup, where: "the whole resource group rg-payments", reads: [Kind.Secret] });
const wide = role("Key Vault Administrator", { handle: "p9XuB2", place: Place.InSubscription, where: "the whole subscription Production", until: days(90) });

// One as Key Vault Reader is: it lists all that is in a vault, and reads no secret's value.
const names = role("Key Vault Reader", { handle: "Rr77Ss", values: false });

// What Go says of an activation. The window has no words of its own for these.
const active = "The role is active. Azure can take some minutes until it works.";
const already = "Azure says that this role is active already. It can take some minutes until it works.";
const waits = "Azure has the request, but somebody has to approve it before the role is active. Ask whoever approves this role, then try the vault again.";
const started = "Azure has the request, but has not said yet that the role is active. Try the vault again in a few minutes.";
const tooLong = "Azure does not give this role for so long. Choose a shorter time.";
const noReason = "Azure wants a reason for this role. Say why you need it.";
const became = (outcome: Outcome, message: string, refusal = Refusal.$zero): Activation => ({ outcome, refusal, message });
// What the dialog says in its own words when it has no role to offer. Only Go knows that there is none: where it
// has not looked, the dialog says why.
const noneLeft = "There is no role to activate for payments-prod any more.";
const notKept = "payments-prod does not keep you out for lack of a role now, so Strongroom has not looked for roles again.";
const waitingFor = "Strongroom is waiting for Azure to let you into payments-prod, and has not looked for roles again.";
const noVaults = "Strongroom could not read your list of vaults, so it has not looked for roles again.";

const rows = () => screen.queryAllByRole("row").slice(1).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());
const panel = (vault = "payments-prod") => within(screen.getByRole("tabpanel", { name: vault }));
/** ways are what the refusal of a vault offers. */
const ways = (vault?: string) => within(panel(vault).getByRole("alert")).getAllByRole("button").map((b) => b.textContent);
const offer = () => screen.findByRole("button", { name: "Activate a role…" });
const box = () => within(screen.getByRole("dialog"));
const send = () => box().getByRole("button", { name: "Activate…" });
const time = () => box().getByRole<HTMLSelectElement>("combobox", { name: "Active for" });
const reason = () => box().getByRole<HTMLInputElement>("textbox", { name: /^Reason/ });
const pick = (name: string) => box().getByRole<HTMLInputElement>("radio", { name: new RegExp(`^${name}`) });
const chosen = () => box().getAllByRole<HTMLInputElement>("radio").filter((r) => r.checked).map((r) => r.closest("label")!.querySelector("bdi")!.textContent);
const said = () => box().getByRole("status").textContent;

/** keeps has a vault keep these kinds back, each for its reason, and show the others. */
const keeps = (reasons: Partial<Record<Kind, Reason>>) =>
  go.Items.mockImplementation(async (name, kind) => {
    const why = reasons[kind];
    if (why) throw trouble(why, why === Reason.Firewall ? { address: "203.0.113.7", public: true } : {});
    return { items: contents[name].filter((i) => i.kind === kind), next: "" };
  });
/** read says how often Go was asked for the things of a kind. */
const read = (kind: Kind) => go.Items.mock.calls.filter((call) => call[1] === kind).length;

/** refused opens a vault that Azure lists and that has no role for the user, who may activate these. */
async function refused(roles: EligibleRole[] = [narrow, wide], problem: Problem | null = null) {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  go.EligibleRoles.mockResolvedValue({ roles, problem });
  return open("payments-prod");
}

/** asked opens the dialog for it as well. */
async function asked(roles?: EligibleRole[], problem?: Problem) {
  const user = await refused(roles, problem);
  await user.click(await offer());
  return user;
}

test("a vault that refuses for lack of a role offers one that can be activated", async () => {
  const user = await refused();
  await offer();
  const alert = panel().getByRole("alert");
  // The other way stays, as the second one.
  expect(within(alert).getAllByRole("button").map((b) => [b.textContent, b.className])).toEqual([
    ["Activate a role…", "primary"],
    ["Give yourself access", ""],
    ["Try again", ""],
  ]);
  expect(alert.textContent).toMatch(/If you manage it yourself, you can do that here\.You can activate a role that opens this vault for a time\.Activate a role…/);
  // Go is asked once for the refusal, however often the window draws it.
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  await panel("web-prod").findByRole("alert");
  await user.click(screen.getByRole("tab", { name: "payments-prod" }));
  await later(30_000);
  expect(go.EligibleRoles.mock.calls).toEqual([["payments-prod"], ["web-prod"]]);
  expect(ways()).toEqual(["Activate a role…", "Give yourself access", "Try again"]);
});

test.each<[string, () => void]>([
  ["has none", () => go.EligibleRoles.mockResolvedValue({ roles: [], problem: null })],
  ["has none and Go says why", () => go.EligibleRoles.mockResolvedValue({ roles: [], problem: trouble(Reason.Other, { message: "Strongroom leaves out a role that Azure gives you with a condition" }).cause as Problem })],
  ["has not answered", () => go.EligibleRoles.mockImplementation(() => new Promise(() => {}))],
  ["cannot be asked", () => go.EligibleRoles.mockRejectedValue(trouble(Reason.Unreachable))],
])("the refusal stays as it is where Azure %s", async (_, answer) => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  answer();
  await open("payments-prod");
  const alert = await screen.findByRole("alert");
  await later(1000);
  expect(go.EligibleRoles).toHaveBeenCalledExactlyOnceWith("payments-prod");
  expect(ways()).toEqual(["Give yourself access", "Try again"]);
  expect(alert.querySelectorAll("button")[0].className).toBe("primary");
  expect(alert.textContent).toMatch(/^You don't have access to this.*A new role can take ten minutes to work\. If you manage it yourself, you can do that here\.Give yourself access/);
  // Nothing waits, and nothing has gone wrong: this was only a look.
  expect(screen.getAllByRole("alert")).toEqual([alert]);
  expect(panel().getByRole("status").textContent).toBe("");
  expect(screen.queryByRole("button", { name: "Dismiss" })).toBeNull();
  expect(panel().getByRole("button", { name: "Refresh" }).getAttribute("data-busy")).toBe("false");
});

test("roles are only looked for where a listed vault shows nothing for lack of a role", async () => {
  const user = start();
  const real = go.Items.getMockImplementation()!;
  /** looked says how often Go was asked for the roles of a vault that answers so. */
  const looked = async (vault: string, problem?: Error) => {
    go.Items.mockImplementation(problem ? () => Promise.reject(problem) : real);
    go.EligibleRoles.mockClear();
    const find = await screen.findByRole("searchbox", { name: "Find a vault" });
    await user.clear(find);
    await user.type(find, `${vault}{Enter}`);
    await (problem ? screen.findByRole("alert") : waitFor(() => expect(rows()).toHaveLength(5)));
    await later(1000);
    const calls = go.EligibleRoles.mock.calls;
    await user.keyboard("{Control>}w{/Control}");
    return calls;
  };
  await screen.findByRole("button", { name: "payments-prod" });
  expect(await looked("payments-prod")).toEqual([]);
  expect(await looked("payments-prod", trouble(Reason.NoPolicy))).toEqual([]);
  expect(await looked("payments-prod", trouble(Reason.Firewall, { address: "203.0.113.7", public: true }))).toEqual([]);
  expect(await looked("payments-prod", trouble(Reason.Unreachable))).toEqual([]);
  expect(await looked("not-listed", trouble(Reason.NoRole))).toEqual([]); // Go would not look for it either
  expect(await looked("payments-prod", trouble(Reason.NoRole))).toEqual([["payments-prod"]]);
});

// As long as the vault shows something, there is no refusal to offer anything in.
test("a vault that only keeps some kinds back has its roles looked for where it shows none of a kind", async () => {
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  go.EligibleRoles.mockResolvedValue({ roles: [wide], problem: null });
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(3));
  await later(1000);
  expect(go.EligibleRoles).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Details" }));
  expect(await offer()).toBeTruthy();
  expect(go.EligibleRoles).toHaveBeenCalledExactlyOnceWith("payments-prod");
});

/** view shows one kind of what is in the vault, or all of them. */
const view = (user: Awaited<ReturnType<typeof open>>, kind: "All" | "Secrets" | "Keys" | "Certificates") => user.click(panel().getByRole("button", { name: new RegExp(`^${kind}`) }));
/** offered is the sentence that goes with the offer of a role, if the refusal has one. */
const offered = () => panel().getByRole("alert").textContent!.match(/You can activate a role[^.]*\./)?.[0];

/** offering lists the roles that the refusal's dialog offers, and closes it. */
async function offering(user: Awaited<ReturnType<typeof open>>) {
  await user.click(await offer());
  const roles = box().getAllByRole("radio").map((r) => r.closest("label")!.querySelector("bdi")!.textContent);
  await user.click(box().getByRole("button", { name: "Cancel" }));
  return roles;
}

// A role that opens nothing of what the user looks at would be activated for nothing.
test("the refusal offers a role only where one opens what is refused in view, and says what it opens", async () => {
  const crypto = role("Key Vault Crypto User", { handle: "Kk55Ll", reads: [Kind.Key, Kind.Certificate] });
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  go.EligibleRoles.mockResolvedValue({ roles: [narrow, crypto, wide], problem: null });
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Details" })); // of the first kind that is missing
  await offer();
  expect(offered()).toBe("You can activate a role that opens its keys for a time.");
  expect(await offering(user)).toEqual(["Key Vault Crypto User", "Key Vault Administrator"]);
  await view(user, "Certificates");
  expect(offered()).toBe("You can activate a role that opens its certificates for a time.");
  expect(go.EligibleRoles).toHaveBeenCalledOnce(); // the vault has not been read again
  // The same vault with nothing to show.
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await user.keyboard("{F5}");
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(2));
  await view(user, "Secrets");
  expect(offered()).toBe("You can activate a role that opens its secrets for a time.");
  expect(await offering(user)).toEqual(["Key Vault Secrets User", "Key Vault Administrator"]);
  await view(user, "All");
  expect(offered()).toBe("You can activate a role that opens this vault for a time.");
  expect(await offering(user)).toEqual(["Key Vault Secrets User", "Key Vault Crypto User", "Key Vault Administrator"]);
});

test("where no role opens all of a vault, the offer names what the one opens that opens the most", async () => {
  const crypto = role("Key Vault Crypto User", { handle: "Kk55Ll", reads: [Kind.Key, Kind.Certificate] });
  await refused([narrow, crypto]);
  await offer();
  expect(offered()).toBe("You can activate a role that opens its keys and certificates for a time.");
});

// A role that lists the secrets and does not read their values shows names. The offer does not promise more.
test("where the role that opens the most shows names only, the offer says so", async () => {
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  go.EligibleRoles.mockResolvedValue({ roles: [names, narrow], problem: null });
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Details" }));
  await offer();
  expect(offered()).toBe("You can activate a role that opens its keys for a time."); // there is no more to a key than Azure lists
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await user.keyboard("{F5}");
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(2));
  await view(user, "Secrets");
  expect(offered()).toBe("You can activate a role that opens its secrets for a time."); // the other role reads their values
  go.EligibleRoles.mockResolvedValue({ roles: [role("Lister", { handle: "Ll88Tt", reads: [Kind.Secret, Kind.Key], values: false })], problem: null });
  await user.keyboard("{F5}");
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(3));
  await waitFor(() => expect(offered()).toBe("You can activate a role that shows the names of its secrets for a time."));
  await view(user, "All");
  expect(offered()).toBe("You can activate a role that shows the names of its secrets and keys for a time.");
  go.EligibleRoles.mockResolvedValue({ roles: [names, narrow], problem: null });
  await user.keyboard("{F5}");
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(4));
  await waitFor(() => expect(offered()).toBe("You can activate a role that shows the names in this vault for a time."));
});

test.each([
  ["after", [names, wide]],
  ["before", [wide, names]],
])("where a role that opens as much reads the values as well, the offer is for that one, also if it comes %s the other", async (_, roles) => {
  await refused(roles);
  await offer();
  expect(offered()).toBe("You can activate a role that opens this vault for a time.");
});

// What Go has found is for the vault as it was read last, whatever the user looks at meanwhile.
test("turning to a kind that is open and back does not ask Go for the roles again", async () => {
  const user = await partly();
  await view(user, "Keys");
  await offer();
  for (let i = 0; i < 3; i++) {
    await view(user, "Secrets");
    await later(100);
    expect(screen.queryByRole("button", { name: "Activate a role…" })).toBeNull();
    await view(user, "Keys");
    await offer();
  }
  await view(user, "Certificates");
  await offer();
  await later(100);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  // The vault as it is read anew is another matter.
  await user.keyboard("{F5}");
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(2));
});

test("where none of the roles opens what is refused in view, the refusal offers none", async () => {
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  go.EligibleRoles.mockResolvedValue({ roles: [narrow], problem: null });
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Details" }));
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledOnce());
  await later(1000);
  expect(ways()).toEqual(["Give yourself access", "Try again"]);
  expect(offered()).toBeUndefined();
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await user.keyboard("{F5}");
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(2));
  await later(1000);
  expect(ways()).toEqual(["Give yourself access", "Try again"]);
  await view(user, "All");
  expect(ways()).toEqual(["Activate a role…", "Give yourself access", "Try again"]);
  expect(offered()).toBe("You can activate a role that opens its secrets for a time.");
  // Go says of every role what it opens. One that came without it would open nothing.
  go.EligibleRoles.mockResolvedValue({ roles: [{ ...wide, reads: null }, { ...narrow, reads: [] }], problem: null });
  await user.keyboard("{F5}");
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(3));
  await later(1000);
  expect(ways()).toEqual(["Give yourself access", "Try again"]);
});

// A new rule of the firewall can work for one kind before it works for the others, and that kind can lack a role.
test("while a vault waits for Azure, its looks leave the refusal and its dialog alone, and Go is asked for the roles once", async () => {
  go.Items.mockRejectedValue(trouble(Reason.Firewall, { address: "203.0.113.7", public: true }));
  go.EligibleRoles.mockResolvedValue({ roles: [narrow, wide], problem: null });
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Let this address through" }));
  keeps({ [Kind.Secret]: Reason.NoRole, [Kind.Key]: Reason.Firewall, [Kind.Certificate]: Reason.Firewall });
  await later(10_100);
  await user.click(screen.getByRole("button", { name: "Details" }));
  await offer();
  const alert = panel().getByRole("alert");
  const looks = read(Kind.Secret);
  for (let i = 0; i < 3; i++) await later(10_100);
  expect(read(Kind.Secret)).toBe(looks + 3); // the firewall may take it back
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  // What the window shows stays until Azure answers otherwise. A screen reader would say the refusal again each time.
  expect(alert.isConnected).toBe(true);
  // Nor does a look take the dialog away from somebody who types.
  await user.click(await offer());
  await user.type(reason(), "on ca");
  for (let i = 0; i < 3; i++) await later(10_100);
  expect(read(Kind.Secret)).toBe(looks + 6);
  await user.keyboard("ll");
  expect(reason().value).toBe("on call");
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Zk3vQ7", 60, "on call"]);
});

test("what Go has found for an older refusal is not offered for a newer one", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  const answers: ((found: Eligibility) => void)[] = [];
  go.EligibleRoles.mockImplementation(() => new Promise((resolve) => answers.push(resolve)));
  const user = await open("payments-prod");
  await screen.findByRole("alert");
  await waitFor(() => expect(answers).toHaveLength(1));
  await act(async () => answers[0]({ roles: [narrow, wide], problem: null }));
  expect(ways()).toEqual(["Activate a role…", "Give yourself access", "Try again"]);
  // The vault refuses once more. Until Go has looked again, nobody knows what there is to activate now.
  await user.click(screen.getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(answers).toHaveLength(2));
  expect(ways()).toEqual(["Give yourself access", "Try again"]);
  await act(async () => answers[1]({ roles: [], problem: null }));
  expect(ways()).toEqual(["Give yourself access", "Try again"]);

  // Nor does an answer land that comes after the refusal that it was for.
  await user.click(screen.getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(answers).toHaveLength(3));
  expect(cancelled).not.toContain("EligibleRoles");
  await user.click(screen.getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(answers).toHaveLength(4));
  expect(cancelled.filter((call) => call === "EligibleRoles")).toHaveLength(1); // nobody waits for the third one any more
  await act(async () => answers[2]({ roles: [narrow, wide], problem: null }));
  expect(ways()).toEqual(["Give yourself access", "Try again"]);
  await act(async () => answers[3]({ roles: [wide], problem: null }));
  expect(ways()).toEqual(["Activate a role…", "Give yourself access", "Try again"]);
  await user.click(await offer());
  expect(box().getAllByRole("radio")).toHaveLength(1);
});

test("what Go has found for one vault is not offered in another", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  let late!: () => void;
  go.EligibleRoles.mockImplementation((vault) =>
    vault === "payments-prod" ? new Promise((resolve) => (late = () => resolve({ roles: [narrow], problem: null }))) : Promise.resolve({ roles: [], problem: null }),
  );
  const user = await open("payments-prod");
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  await panel("web-prod").findByRole("alert");
  await act(async () => late()); // while the other vault is in view
  expect(ways("web-prod")).toEqual(["Give yourself access", "Try again"]);
  await user.click(screen.getByRole("tab", { name: "payments-prod" }));
  expect(ways()).toEqual(["Activate a role…", "Give yourself access", "Try again"]);
  await user.click(await offer());
  expect(screen.getByRole("dialog", { name: "Activate a role for payments-prod" })).toBeTruthy();
});

test("nobody waits for the roles of a vault that is closed", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  go.EligibleRoles.mockImplementation(() => new Promise(() => {}));
  const user = await open("payments-prod");
  await screen.findByRole("alert");
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalled());
  expect(cancelled).not.toContain("EligibleRoles");
  await user.keyboard("{Control>}w{/Control}");
  expect(cancelled).toContain("EligibleRoles");
});

test("the dialog says of each role what it opens, if that is not all of the vault", async () => {
  const crypto = role("Key Vault Crypto User", { handle: "Kk55Ll", reads: [Kind.Key, Kind.Certificate] });
  await asked([narrow, crypto, wide]);
  const told = box().getAllByRole("radio").map((r) => r.closest("label")!.querySelector("small")!.textContent!.match(/Opens[^.]*\./)?.[0]);
  expect(told).toEqual(["Opens secrets only.", "Opens keys and certificates only.", undefined]);
});

test("the dialog says of a role that shows the secrets by name that their values stay closed", async () => {
  const both = role("Lister", { handle: "Ll88Tt", reads: [Kind.Secret, Kind.Key], values: false });
  const one = role("Secrets Lister", { handle: "Uu99Vv", reads: [Kind.Secret], values: false });
  const crypto = role("Key Vault Crypto User", { handle: "Kk55Ll", reads: [Kind.Key, Kind.Certificate], values: false });
  await asked([names, both, one, crypto, narrow, wide]);
  const told = box().getAllByRole("radio").map((r) => r.closest("label")!.querySelector("small")!.textContent!.replace(/^Active on [^.]*\./, "").replace(/ You can activate it until .*$/, ""));
  expect(told).toEqual([
    " Shows names only. The values of secrets stay closed.",
    " Opens secrets and keys only, without the values of secrets.",
    " Opens secrets only, without their values.",
    " Opens keys and certificates only.", // there are no values to keep closed
    " Opens secrets only.",
    "",
  ]);
});

// Whoever is kept from the secrets most often wants their values. Where no secrets are in view, the first role
// is the one that reaches the least, as before.
test("until the user chooses, the role that is chosen is the first one that reads the values of secrets, where secrets are refused", async () => {
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  go.EligibleRoles.mockResolvedValue({ roles: [names, narrow, wide], problem: null });
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Details" })); // of the keys
  await user.click(await offer());
  expect(box().getAllByRole("radio")).toHaveLength(2);
  expect(chosen()).toEqual(["Key Vault Reader"]);
  await user.click(box().getByRole("button", { name: "Cancel" }));
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await user.keyboard("{F5}");
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(2));
  await view(user, "Secrets");
  await user.click(await offer());
  expect(box().getAllByRole("radio")).toHaveLength(3);
  expect(chosen()).toEqual(["Key Vault Secrets User"]);
  await user.click(box().getByRole("button", { name: "Cancel" }));
  // One that shows names is better than none.
  go.EligibleRoles.mockResolvedValue({ roles: [names], problem: null });
  await user.keyboard("{F5}");
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(3));
  await user.click(await offer());
  await waitFor(() => expect(chosen()).toEqual(["Key Vault Reader"]));
});

test("the dialog says where each role will be active before anything is asked", async () => {
  const own = role("Key Vault Reader");
  await asked([own, narrow, wide]);
  expect(screen.getByRole("dialog", { name: "Activate a role for payments-prod" })).toBeTruthy();
  expect(box().getByText("A role stays active for the time that you choose, and Strongroom cannot end it before then. It asks you once more before it asks Azure for the role.")).toBeTruthy();
  const roles = within(box().getByRole("radiogroup", { name: "Role" })).getAllByRole<HTMLInputElement>("radio");
  // A role for more than the vault says so in words.
  expect(roles.map((r) => [r.closest("label")!.textContent, r.checked])).toEqual([
    ["Key Vault Reader Active on this vault.", true],
    ["Key Vault Secrets User Active on the whole resource group rg-payments, not only on this vault. Opens secrets only.", false],
    [`Key Vault Administrator Active on the whole subscription Production, not only on this vault. You can activate it until ${date(wide.until)}.`, false],
  ]);
  expect(date(wide.until)).not.toBe("");
  // A screen reader says all of that for the role that the keyboard is on.
  expect(pick("Key Vault Secrets User")).toBe(box().getByRole("radio", { name: "Key Vault Secrets User Active on the whole resource group rg-payments, not only on this vault. Opens secrets only." }));
  expect([...time().options].map((o) => [o.text, o.value, o.selected])).toEqual([
    ["30 minutes", "30", false],
    ["1 hour", "60", true],
    ["2 hours", "120", false],
    ["4 hours", "240", false],
    ["8 hours", "480", false],
  ]);
  // Nobody has to give a reason, and whoever does knows where it ends up.
  expect(box().getByRole("textbox", { name: "Reason, which Azure keeps with the activation" })).toBe(reason());
  expect([reason().value, reason().maxLength, reason().required]).toEqual(["", 500, false]);
  expect(["autocomplete", "autocorrect", "autocapitalize", "spellcheck"].map((a) => reason().getAttribute(a))).toEqual(["off", "off", "off", "false"]);
  expect(box().getAllByRole("button").map((b) => [b.textContent, b.className])).toEqual([["Cancel", ""], ["Activate…", "primary"]]);
  expect(go.ActivateRole).not.toHaveBeenCalled();
});

// Whoever makes a role or names a subscription writes these, and Go's words quote Azure.
test("what Azure calls a role and its place is text, and never markup", async () => {
  const named = role("<img src=x onerror=alert(1)>", { place: Place.InSubscription, where: "the whole subscription <b>Production</b>" });
  await asked([named], trouble(Reason.Other, { message: "azure says <i>more</i>" }).cause as Problem);
  expect(box().getByRole("radio").closest("label")!.textContent).toBe("<img src=x onerror=alert(1)> Active on the whole subscription <b>Production</b>, not only on this vault.");
  expect(box().getByText("Azure says <i>more</i>")).toBeTruthy();
  expect(screen.getByRole("dialog").querySelector("img, b, i")).toBeNull();
  expect(screen.getByRole("dialog").querySelector("[title]")).toBeNull();
});

// A name that is written from right to left would otherwise turn the words around it.
test("what Azure calls a role and its place each keep their own direction", async () => {
  await asked([role("מנהל כספות", { place: Place.InSubscription, where: "the whole subscription ייצור" })]);
  const names = box().getByRole("radio").closest("label")!.querySelectorAll("bdi");
  expect([...names].map((b) => b.textContent)).toEqual(["מנהל כספות", "the whole subscription ייצור"]);
});

test("what Go says about the roles that it has not found is a note in the dialog", async () => {
  const more = "Azure has more roles for you here than Strongroom looks at. It looked at the first 20 only, so one that opens this vault may be missing. The Azure portal has them all";
  const user = await asked([narrow], trouble(Reason.Other, { message: more }).cause as Problem);
  expect(box().getByText(more).className).toBe("hint");
  expect(box().queryByRole("alert")).toBeNull(); // nothing that the user has to act on
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

test("without such a note the dialog has none", async () => {
  await asked([narrow]);
  expect(screen.getByRole("dialog").querySelectorAll("p.hint")).toHaveLength(1); // the one of the reason
  expect(box().getByText("Not every role wants one.").className).toBe("hint");
});

test("Go gets what stands for the role, the time and the reason, and nothing else about the role", async () => {
  const user = await asked();
  await user.click(send()); // the made-up user says no
  await waitFor(() => expect(send().getAttribute("aria-disabled")).toBe("false"));
  expect(go.ActivateRole.mock.calls).toEqual([["payments-prod", "Zk3vQ7", 60, ""]]);
  await user.click(pick("Key Vault Administrator"));
  await user.selectOptions(time(), "4 hours");
  await user.type(reason(), " on call for the payments team {Enter}");
  expect(go.ActivateRole.mock.calls[1]).toEqual(["payments-prod", "p9XuB2", 240, " on call for the payments team "]); // as it was typed: Go checks it
  expect(go.ActivateRole).toHaveBeenCalledTimes(2);
});

test("the roles are one group for the keyboard, which the arrows go through", async () => {
  const user = await asked();
  // A browser takes radio buttons of one name for a group, and each one without a name for a group of its own.
  const names = box().getAllByRole<HTMLInputElement>("radio").map((r) => r.name);
  expect(names[0]).not.toBe("");
  expect(names).toEqual([names[0], names[0]]);
  pick("Key Vault Secrets User").focus();
  await user.keyboard("{ArrowDown}");
  expect(chosen()).toEqual(["Key Vault Administrator"]);
  expect(document.activeElement).toBe(pick("Key Vault Administrator"));
  await user.keyboard("{ArrowUp}");
  expect(chosen()).toEqual(["Key Vault Secrets User"]);
});

// Azure can give somebody the same role for the same place twice, for example through two groups.
test("two roles that read the same are told apart by what stands for them", async () => {
  const user = await asked([{ ...narrow, handle: "Aa11Bb" }, { ...narrow, handle: "Cc22Dd" }]);
  const checked = () => box().getAllByRole<HTMLInputElement>("radio").map((r) => r.checked);
  expect(checked()).toEqual([true, false]);
  await user.click(box().getAllByRole("radio")[1]);
  expect(checked()).toEqual([false, true]);
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Cc22Dd", 60, ""]);
});

test("while Go asks and sends, the dialog stays and nothing is asked twice", async () => {
  const user = await asked();
  let answer!: (a: Activation | null) => void;
  go.ActivateRole.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  await user.click(pick("Key Vault Administrator"));
  await user.selectOptions(time(), "8 hours");
  await user.type(reason(), "on call{Enter}");
  const button = box().getByRole("button", { name: "Activating…" });
  // The fields let go of the keyboard, so somebody else has to have it.
  expect(document.activeElement).toBe(button);
  expect(time().closest("fieldset")!.disabled).toBe(true);
  expect(pick("Key Vault Secrets User").closest("fieldset")!.closest("fieldset:disabled")).toBeTruthy();
  await user.click(button);
  await user.keyboard("{Enter}");
  expect(go.ActivateRole).toHaveBeenCalledOnce();
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(false); // Escape
  dialog.close(); // what some browsers do at the second Escape
  fireEvent(dialog, new Event("close"));
  expect(screen.getByRole<HTMLDialogElement>("dialog").open).toBe(true);
  expect(box().getByRole("button", { name: "Cancel" }).getAttribute("aria-disabled")).toBe("true");
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.getByRole("dialog")).toBeTruthy();
  expect(cancelled).not.toContain("ActivateRole"); // nor does the window give up on a request that may be on its way

  // The user says no, and the dialog is as it was.
  const tries = go.Items.mock.calls.length;
  await act(async () => answer(null));
  expect(send().getAttribute("aria-disabled")).toBe("false");
  expect(time().closest("fieldset")!.disabled).toBe(false);
  expect([chosen(), time().value, reason().value]).toEqual([["Key Vault Administrator"], "480", "on call"]);
  expect(said()).toBe("");
  expect(box().queryByRole("alert")).toBeNull();
  // Now it closes as any other, and the vault is where it was.
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(true);
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.Items.mock.calls.length).toBe(tries);
  expect(ways()).toEqual(["Activate a role…", "Give yourself access", "Try again"]);
});

/** request has Go keep a request for a role until the test answers it. */
const request = () => {
  let answer!: (a: Activation | null) => void;
  let fail!: (e: unknown) => void;
  go.ActivateRole.mockImplementationOnce(() => new Promise((resolve, reject) => ([answer, fail] = [resolve, reject])));
  return { answer: (a: Activation | null) => act(async () => answer(a)), fail: (e: unknown) => act(async () => fail(e)) };
};

/** partly opens a vault that shows its secrets and keeps the rest back for lack of a role, with a role to activate for that. */
async function partly() {
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  go.EligibleRoles.mockResolvedValue({ roles: [wide], problem: null });
  return open("payments-prod", "db-password");
}

// Each of these reads the vault again when it ends, and that can be while a dialog for a role is open.
const meanwhile: [string, () => Promise<{ user: Awaited<ReturnType<typeof open>>; end: () => Promise<void> }>][] = [
  [
    "a deletion",
    async () => {
      const user = await partly();
      let end!: (yes: boolean) => void;
      go.DeleteSecret.mockImplementationOnce(() => new Promise((resolve) => (end = resolve)));
      await user.click(await screen.findByRole("button", { name: "Delete secret" }));
      await user.click(screen.getByRole("button", { name: /^Keys/ }));
      return { user, end: () => act(async () => end(true)) };
    },
  ],
  [
    "an older value that becomes the current one",
    async () => {
      const user = await partly();
      await user.click(await screen.findByTitle("1".repeat(32)));
      let end!: () => void;
      const real = go.MakeCurrent.getMockImplementation()!;
      go.MakeCurrent.mockImplementationOnce((...args) => new Promise((resolve) => (end = () => resolve(real(...args)))) as never);
      await user.click(await screen.findByRole("button", { name: "Make current" }));
      await user.click(screen.getByRole("button", { name: /^Keys/ }));
      return { user, end: () => act(async () => end()) };
    },
  ],
  [
    "access that the user gives themselves",
    async () => {
      go.Items.mockRejectedValue(trouble(Reason.NoRole));
      go.EligibleRoles.mockResolvedValue({ roles: [wide], problem: null });
      const user = await open("payments-prod");
      let end!: (yes: boolean) => void;
      go.GrantAccess.mockImplementationOnce(() => new Promise((resolve) => (end = resolve)));
      await user.click(await screen.findByRole("button", { name: "Give yourself access" }));
      return { user, end: () => act(async () => end(true)) };
    },
  ],
];

// Nobody else would say what Azure has made of the request.
test.each(meanwhile)("once a request is sent, the dialog stays until the user closes it, also when %s ends meanwhile", async (_, begin) => {
  const { user, end } = await begin();
  await user.click(await offer());
  const asked = request();
  await user.type(reason(), "on call{Enter}");
  const reads = go.Items.mock.calls.length;
  keeps({}); // somebody else may have given the user a role by then
  await end();
  await later(500);
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads); // the vault was read again, and has opened
  expect(screen.queryByRole("button", { name: "Activate a role…" })).toBeNull();
  expect(box().getByRole("button", { name: "Activating…" })).toBeTruthy();
  await asked.answer(became(Outcome.Waiting, waits));
  await later(500);
  expect(said()).toBe(notKept + waits); // the vault has opened, so nobody has looked for roles and the form has nothing to offer
  expect(send().getAttribute("aria-disabled")).toBe("true");
  expect(reason().value).toBe("on call");
  expect(document.activeElement).toBe(box().getByRole("button", { name: "Done" }));
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.ActivateRole).toHaveBeenCalledOnce();
});

test("while the vault waits for Azure behind a request that was sent, the dialog says that, and not that there is no role", async () => {
  const { user, end } = await meanwhile[2][1]();
  await user.click(await offer());
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Waiting, waits));
  await user.click(send());
  await waitFor(() => expect(said()).toBe(waits));
  // The user has the roles now, and they do not work yet. Each answer of the vault takes a while.
  go.Items.mockImplementation(async () => {
    await new Promise((resolve) => setTimeout(resolve, 2000));
    throw trouble(Reason.NoRole);
  });
  await end();
  // Nobody looks for roles: not while the vault is read for the wait, not between two looks, and not during one.
  for (const wait of [500, 2000, 10_100]) {
    await later(wait);
    expect(said()).toBe(waitingFor + waits);
  }
  expect(panel().getByRole("heading", { name: "Waiting for Azure to let you in", hidden: true })).toBeTruthy();
  expect(box().queryAllByRole("radio")).toEqual([]);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  await later(2000);
  keeps({});
  await later(10_100);
  expect(said()).toBe(notKept + waits);
});

// Nothing was sent, so there is nothing that only the dialog could say.
test("after a no to Go's question, the dialog goes with its refusal as before", async () => {
  const { user, end } = await meanwhile[2][1]();
  await user.click(await offer());
  await user.click(send()); // the made-up user says no
  await waitFor(() => expect(send().getAttribute("aria-disabled")).toBe("false"));
  keeps({}); // somebody else may have given the user a role by then
  await end();
  await later(500);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(rows()).toHaveLength(5);
});

// The kind in view is read again, and Go looks for its roles afterwards. That another kind waits for Azure
// meanwhile says nothing about that.
test("while a vault is read again and another kind of it waits for Azure, the dialog says that the roles are looked for", async () => {
  const crypto = role("Key Vault Crypto User", { handle: "Kk55Ll", reads: [Kind.Key] });
  const user = await asked([narrow, crypto]);
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  go.EligibleRoles.mockResolvedValue({ roles: [crypto], problem: null });
  await user.click(send()); // the secrets are waited for from here on
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  await user.click(panel().getByRole("button", { name: "Details" })); // of the keys
  await user.click(await offer());
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.SignIn, { message: "Azure asks for more proof that it is you", signIn: "what-go-made-up" }));
  await user.click(send());
  // A new sign-in has all of the vault read again, and each answer takes a while.
  go.Items.mockImplementation(async () => {
    await new Promise((resolve) => setTimeout(resolve, 2000));
    throw trouble(Reason.NoRole);
  });
  go.EligibleRoles.mockResolvedValue({ roles: [{ ...crypto, handle: "Mm66Nn" }], problem: null });
  await user.click(within(await box().findByRole("alert")).getByRole("button", { name: "Sign in" }));
  await later(500);
  expect(said()).toBe("Looking for the roles again…");
  expect(send().getAttribute("aria-disabled")).toBe("true");
  await later(2000);
  await waitFor(() => expect(send().getAttribute("aria-disabled")).toBe("false"));
  expect(said()).toBe("");
  expect(chosen()).toEqual(["Key Vault Crypto User"]);
});

test("an answer that is not clear is said as well after the vault was read again, and the vault is asked when the dialog closes", async () => {
  const { user, end } = await meanwhile[2][1]();
  await user.click(await offer());
  const asked = request();
  await user.click(send());
  await end();
  await asked.fail(trouble(Reason.Unsure, { message: "the change was sent, but the answer to it did not end in time" }));
  expect((await box().findByRole("alert")).textContent).toMatch(/^It is not clear whether that workedThe role may be active\./);
  await later(30_000);
  expect(box().getByRole("alert")).toBeTruthy();
  const reads = go.Items.mock.calls.length;
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads);
});

test("while the user only chooses, a vault that is read again and refuses as before keeps the dialog, with the roles that Go finds then", async () => {
  const { user, end } = await meanwhile[0][1]();
  await user.click(await offer());
  await user.type(reason(), "on call");
  let answer!: (found: Eligibility) => void;
  go.EligibleRoles.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  await end();
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(2));
  // Go has forgotten what stood for the role before. Until it has answered, there is nothing to ask for.
  expect(send().getAttribute("aria-disabled")).toBe("true");
  await user.click(send());
  expect(go.ActivateRole).not.toHaveBeenCalled();
  // It has made up something new to stand for the role.
  await act(async () => answer({ roles: [{ ...wide, handle: "Cc22Dd" }], problem: null }));
  expect(send().getAttribute("aria-disabled")).toBe("false");
  expect([chosen(), time().value, reason().value]).toEqual([["Key Vault Administrator"], "60", "on call"]);
  await user.click(send());
  expect(go.ActivateRole.mock.calls).toEqual([["payments-prod", "Cc22Dd", 60, "on call"]]);
});

test.each<[string, number, () => void]>([
  ["has opened", 0, () => keeps({})],
  ["refuses for another reason", 0, () => keeps({ [Kind.Key]: Reason.Firewall, [Kind.Certificate]: Reason.Firewall })],
  ["waits for the access that the user has given themselves", 2, () => {}],
])("while the user only chooses, the dialog goes with its refusal when the vault is read again and %s", async (_, way, change) => {
  const { user, end } = await meanwhile[way][1]();
  await user.click(await offer());
  await user.type(reason(), "on call");
  change();
  await end();
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(screen.queryByRole("button", { name: "Activate a role…" })).toBeNull();
  expect(go.ActivateRole).not.toHaveBeenCalled();
});

// A vault that Azure does not list opens when Go says yes to it, and that can be while Go asks about a role in another tab.
test("a request that is on its way stays in sight when another vault opens meanwhile", async () => {
  go.Settings.mockResolvedValue({ ...(await go.Settings()), pins: ["build-agents"] });
  let allow!: (yes: boolean) => void;
  go.AllowVault.mockImplementationOnce(() => new Promise((resolve) => (allow = resolve)) as never);
  const user = await refused();
  await user.click(screen.getByRole("button", { name: "build-agents" }));
  await user.click(await offer());
  let answer!: (a: Activation) => void;
  go.ActivateRole.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  await user.click(send());
  await act(async () => allow(true));
  expect(screen.getByRole("tab", { name: "build-agents, not looked at yet" })).toBeTruthy();
  expect(box().getByRole("button", { name: "Activating…" })).toBeTruthy();
  await act(async () => answer(became(Outcome.Waiting, waits)));
  expect(said()).toBe(waits);
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

test.each([
  ["Azure says that the role is active", became(Outcome.Active, active)],
  ["Azure says that it was active already", became(Outcome.Refused, already, Refusal.AlreadyActive)],
])("when %s, the dialog closes and the vault opens by itself as soon as Azure lets it", async (_, outcome) => {
  const user = await asked();
  const told = screen.getAllByRole("status"); // screen readers only read out what changes in these
  const heard = () => told.map((e) => e.textContent).join(" ");
  const before = go.Items.mock.calls.length;
  go.ActivateRole.mockResolvedValueOnce(outcome);
  await user.click(pick("Key Vault Administrator"));
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  // Go's words, where the wait for a new role has its own.
  const waiting = screen.getByRole("heading", { name: "Waiting for Azure to let you in" }).parentElement!;
  expect(waiting.textContent).toBe(`Waiting for Azure to let you in${outcome.message} The vault opens here by itself.`);
  await waitFor(() => expect(go.Items.mock.calls.length).toBeGreaterThan(before)); // it may work at once
  // Who cannot see hears both: what Go says of the role, and that the window waits.
  expect(panel().getByRole("status").textContent).toBe(`${outcome.message} Waiting for Azure to let you in`);
  for (let i = 0; i < 3; i++) {
    const tries = go.Items.mock.calls.length;
    await later(10_100);
    expect(go.Items.mock.calls.length).toBeGreaterThan(tries);
    expect(waiting.isConnected).toBe(true);
    expect(screen.queryByRole("alert")).toBeNull();
  }
  expect(go.ActivateRole).toHaveBeenCalledOnce();
  expect(go.EligibleRoles).toHaveBeenCalledOnce(); // there is no refusal to look for roles for
  go.Items.mockImplementation(async (name, kind) => ({ items: contents[name].filter((i) => i.kind === kind), next: "" }));
  await later(10_100);
  expect(rows()).toHaveLength(5);
  expect(heard()).toMatch(/payments-prod is open now/);
});

// Nothing opens that the role does not read, however long anybody waits.
test.each([
  ["Azure says that the role is active", became(Outcome.Active, active)],
  ["Azure says that it was active already", became(Outcome.Refused, already, Refusal.AlreadyActive)],
])("when %s for a role that opens a part of the vault, the window waits for that part and the rest refuses as before", async (_, outcome) => {
  const user = await asked();
  const told = screen.getAllByRole("status");
  const heard = () => told.map((e) => e.textContent).join(" ");
  go.ActivateRole.mockResolvedValueOnce(outcome);
  go.EligibleRoles.mockResolvedValue({ roles: [wide], problem: null }); // the other one is active now
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  // The vault does not say that it will open: its keys and certificates will not.
  expect(screen.queryByText(/Waiting for Azure to let you in/)).toBeNull();
  expect(screen.queryByText(/vault opens/)).toBeNull();
  expect(panel().getByRole("status").textContent).toBe(
    `${outcome.message} Secrets are still missing. They come by themselves, as soon as Azure lets you see them.Keys and certificates are missing. You don't have access to this.Details`,
  );
  // Only what the role opens is looked at again.
  const [secrets, others] = [read(Kind.Secret), read(Kind.Key) + read(Kind.Certificate)];
  for (let i = 0; i < 3; i++) await later(10_100);
  expect(read(Kind.Secret)).toBe(secrets + 3);
  expect(read(Kind.Key) + read(Kind.Certificate)).toBe(others);
  // The rest is refused as it was, and offers what opens it.
  await user.click(panel().getByRole("button", { name: "Details" }));
  expect(await offer()).toBeTruthy();
  expect(ways()).toEqual(["Activate a role…", "Give yourself access", "Try again"]);
  expect(offered()).toBe("You can activate a role that opens its keys for a time.");
  await view(user, "Secrets");
  expect(panel().getByRole("heading", { name: "Waiting for Azure to let you in" }).parentElement!.textContent).toBe(`Waiting for Azure to let you in${outcome.message} The secrets open here by themselves.`);
  await view(user, "All");
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  await later(10_100);
  expect(rows()).toHaveLength(3);
  expect(heard()).toMatch(/Secrets are open now/);
  expect(heard()).not.toMatch(/payments-prod is open now|still missing/);
  expect(panel().getByRole("status").textContent).toMatch(/Keys and certificates are missing\. You don't have access to this\.Details$/);
  const all = go.Items.mock.calls.length;
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(all);
});

// What was said of the first role's kinds is not about the second one's, which nobody has looked at yet.
test("when a second role is active, nobody hears that its kinds are open before they are", async () => {
  const crypto = role("Key Vault Crypto User", { handle: "Kk55Ll", reads: [Kind.Key] });
  const user = await asked([narrow, crypto]);
  go.ActivateRole.mockResolvedValue(became(Outcome.Active, active));
  go.EligibleRoles.mockResolvedValue({ roles: [crypto], problem: null });
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  await later(10_100);
  const told = panel().getByRole("status");
  expect(told.textContent).toMatch(/^Secrets are open now/);
  await user.click(panel().getByRole("button", { name: "Details" })); // of the keys
  await user.click(await offer());
  const heard: string[] = [];
  const watch = new MutationObserver(() => heard.push(told.textContent!));
  watch.observe(told, { subtree: true, childList: true, characterData: true });
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  expect(heard).not.toEqual([]);
  expect(heard.filter((said) => /keys are open now/i.test(said))).toEqual([]);
  // It is said once they are.
  keeps({ [Kind.Certificate]: Reason.NoRole });
  await later(10_100);
  watch.disconnect();
  expect(heard.at(-1)).toMatch(/keys are open now/i);
});

// The role opens all of the vault, and the vault listed its secrets before.
test("of what the vault listed when a role became active, nobody hears that it has opened", async () => {
  const user = await partly();
  await user.click(await screen.findByRole("button", { name: "Details" })); // of the keys
  await user.click(await offer());
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  keeps({});
  await later(10_100);
  await view(user, "All");
  expect(rows()).toHaveLength(5);
  expect(panel().getByRole("status").textContent).toBe("Keys and certificates are open now");
});

// Each kind waits for what was done for it. What is done for other kinds later is not about it.
test("a second role that is active does not end the wait for the first one", async () => {
  const crypto = role("Key Vault Crypto User", { handle: "Kk55Ll", reads: [Kind.Key] });
  const user = await asked([narrow, crypto]);
  go.ActivateRole.mockResolvedValue(became(Outcome.Active, active));
  go.EligibleRoles.mockResolvedValue({ roles: [crypto], problem: null });
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  await user.click(panel().getByRole("button", { name: "Details" })); // of the keys
  await user.click(await offer());
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  const waiting = () => panel().getByRole("heading", { name: "Waiting for Azure to let you in" }).parentElement!.textContent;
  expect(waiting()).toBe(`Waiting for Azure to let you in${active} The keys open here by themselves.`);
  await view(user, "Secrets");
  expect(waiting()).toBe(`Waiting for Azure to let you in${active} The secrets open here by themselves.`);
  await view(user, "All");
  expect(panel().getByRole("status").textContent).toBe(
    `${active} Secrets and keys are still missing. They come by themselves, as soon as Azure lets you see them.Certificates are missing. You don't have access to this.Details`,
  );
  // Both are looked at, and what no role opens is not.
  const before = [read(Kind.Secret), read(Kind.Key), read(Kind.Certificate)];
  await later(10_100);
  expect([read(Kind.Secret), read(Kind.Key), read(Kind.Certificate)]).toEqual([before[0] + 1, before[1] + 1, before[2]]);
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  await later(10_100);
  expect(rows()).toHaveLength(3);
  expect(panel().getByRole("status").textContent).toMatch(/Keys are still missing/);
  keeps({ [Kind.Certificate]: Reason.NoRole });
  await later(10_100);
  expect(rows()).toHaveLength(4);
  expect(panel().getByRole("status").textContent).toMatch(/^Secrets and keys are open now/);
});

test("a role that is active does not end the wait for the access that the user has given themselves", async () => {
  const user = await refused([narrow]);
  await offer();
  let granted!: (yes: boolean) => void;
  go.GrantAccess.mockImplementationOnce(() => new Promise((resolve) => (granted = resolve)));
  await user.click(screen.getByRole("button", { name: "Give yourself access" }));
  await user.click(await offer());
  let answer!: (said: Activation) => void;
  go.ActivateRole.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  await user.click(send());
  await act(async () => granted(true));
  await later(1000);
  await act(async () => answer(became(Outcome.Active, active)));
  await later(1000);
  // Each wait has its words, and all of the vault is waited for.
  expect(panel().getByRole("heading", { name: "Waiting for Azure to let you in" }).parentElement!.textContent).toBe(
    `Waiting for Azure to let you in${active} You have the roles now. It can take up to ten minutes until they work. The vault opens here by itself.`,
  );
  const before = [read(Kind.Secret), read(Kind.Key), read(Kind.Certificate)];
  await later(10_100);
  expect([read(Kind.Secret), read(Kind.Key), read(Kind.Certificate)]).toEqual(before.map((n) => n + 1));
  keeps({});
  await later(10_100);
  expect(rows()).toHaveLength(5);
  expect(panel().getByRole("status").textContent).toMatch(/^payments-prod is open now/);
});

// The firewall lets the kinds in one after the other, and the first one of them has no role for the user.
test("a role that is active for one kind does not end the wait for the firewall's new rule", async () => {
  go.Items.mockRejectedValue(trouble(Reason.Firewall, { address: "203.0.113.7", public: true }));
  go.EligibleRoles.mockResolvedValue({ roles: [narrow], problem: null });
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Let this address through" }));
  keeps({ [Kind.Secret]: Reason.NoRole, [Kind.Key]: Reason.Firewall, [Kind.Certificate]: Reason.Firewall });
  await later(10_100);
  await user.click(panel().getByRole("button", { name: "Details" })); // of the secrets
  await user.click(await offer());
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  await view(user, "All");
  expect(panel().getByRole("heading", { name: "Waiting for Azure to let you in" }).parentElement!.textContent).toBe(
    `Waiting for Azure to let you in${active} The firewall has its new rule. It can take a few minutes until it works. The vault opens here by itself.`,
  );
  keeps({});
  await later(10_100);
  expect(rows()).toHaveLength(5);
});

// The role is active all the same, and nothing else would say so.
test("when a role is active and the vault refuses for another reason, the window still says Go's words", async () => {
  const user = await asked();
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  await user.click(pick("Key Vault Administrator"));
  go.Items.mockRejectedValue(trouble(Reason.Firewall, { address: "203.0.113.7", public: true }));
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  expect(screen.queryByText(/Waiting for Azure to let you in/)).toBeNull();
  expect(panel().getByRole("status").textContent).toBe(active);
  expect(ways()).toEqual(["Let this address through", "Try again"]);
  // It is said once: not again with what is still missing.
  keeps({ [Kind.Secret]: Reason.NoRole, [Kind.Key]: Reason.Firewall, [Kind.Certificate]: Reason.Firewall });
  await user.keyboard("{F5}");
  await later(1000);
  expect(panel().getByRole("status").textContent).toBe(
    `${active} Secrets are still missing. They come by themselves, as soon as Azure lets you see them.Keys and certificates are missing. The vault's firewall keeps you out.Details`,
  );
  // Once the vault is open, there is nothing left to say about the role.
  keeps({});
  await later(10_100);
  expect(rows()).toHaveLength(5);
  expect(panel().getByRole("status").textContent).toBe("payments-prod is open now");
});

// A look without an answer says nothing about the role: the network was away for a moment, or Azure was busy.
test.each([Reason.Unreachable, Reason.Throttled, Reason.Intercepted])("a look that Azure does not answer does not end the wait for a role: %s", async (reason) => {
  const user = await asked();
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  go.EligibleRoles.mockResolvedValue({ roles: [wide], problem: null });
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  keeps({ [Kind.Secret]: reason, [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  await later(10_100);
  expect(panel().getByRole("status").textContent).toMatch(/Secrets are still missing/);
  const looks = read(Kind.Secret);
  await later(10_100);
  expect(read(Kind.Secret)).toBe(looks + 1);
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  await later(10_100);
  expect(rows()).toHaveLength(3);
});

test("waiting for an active role ends after ten minutes, with what there is to activate then", async () => {
  const user = await asked();
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  await user.click(pick("Key Vault Administrator"));
  await user.click(send());
  await screen.findByRole("heading", { name: "Waiting for Azure to let you in" });
  go.EligibleRoles.mockResolvedValue({ roles: [wide], problem: null });
  for (let i = 0; i < 61; i++) await later(10_100);
  expect(ways()).toEqual(["Activate a role…", "Give yourself access", "Try again"]);
  expect(go.EligibleRoles).toHaveBeenCalledTimes(2);
  const tries = go.Items.mock.calls.length;
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(tries);
  // The dialog is for the refusal that shows now.
  expect(screen.queryByRole("dialog")).toBeNull();
  await user.click(await offer());
  expect(chosen()).toEqual(["Key Vault Administrator"]);
});

const buttons = () => box().getAllByRole("button").map((b) => [b.textContent, b.className]);

test.each([
  ["somebody has to approve it", became(Outcome.Waiting, waits)],
  ["Azure has not said yet that the role is active", became(Outcome.Started, started)],
])("a request that Azure has, while %s, is said in Go's words, and the dialog is done with", async (_, outcome) => {
  const user = await asked();
  const tries = go.Items.mock.calls.length;
  go.ActivateRole.mockResolvedValueOnce(outcome);
  await user.click(pick("Key Vault Administrator"));
  await user.click(send());
  await waitFor(() => expect(said()).toBe(outcome.message));
  // The request is with Azure, so there is nothing to cancel, and nothing to send once more. The other role can still be asked for.
  expect(buttons()).toEqual([["Activate…", ""], ["Done", "primary"]]);
  expect(send().getAttribute("aria-disabled")).toBe("true");
  expect(document.activeElement).toBe(box().getByRole("button", { name: "Done" }));
  expect(box().queryByRole("alert")).toBeNull();
  expect(time().closest("fieldset")!.disabled).toBe(false);
  expect(chosen()).toEqual(["Key Vault Administrator"]);
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  // The vault is as shut as before, and the user tries it when Go's words say so.
  expect(screen.queryByText(/Waiting for Azure to let you in/)).toBeNull();
  expect(go.Items.mock.calls.length).toBe(tries);
  expect(ways()).toEqual(["Activate a role…", "Give yourself access", "Try again"]);
});

// Whoever holds Enter to send would close what Azure has made of the request before they have read it.
test("a key that is still down when Azure answers does not close what the dialog says of the request", async () => {
  await asked();
  // Enter presses a button when it goes down, and again and again while it is held.
  const enter = (repeat: boolean) => {
    const on = document.activeElement!;
    if (fireEvent.keyDown(on, { key: "Enter", code: "Enter", repeat })) fireEvent.click(on);
  };
  const sent = request();
  act(() => send().focus());
  enter(false);
  enter(true);
  expect(go.ActivateRole).toHaveBeenCalledOnce();
  await sent.answer(became(Outcome.Waiting, waits));
  expect(document.activeElement).toBe(box().getByRole("button", { name: "Done" }));
  enter(true);
  enter(true);
  expect(said()).toBe(waits);
  // Tab still leads on, and once the key has come up, it is a new press.
  expect(fireEvent.keyDown(document.activeElement!, { key: "Tab", code: "Tab", repeat: true })).toBe(true);
  enter(false);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.ActivateRole).toHaveBeenCalledOnce();
});

// Enter on the button sends the form, again and again while it is held.
test("a key that is still down when a request gets no clear answer does not send the request again", async () => {
  await asked();
  const enter = (repeat: boolean) => {
    const on = document.activeElement!;
    if (fireEvent.keyDown(on, { key: "Enter", code: "Enter", repeat })) fireEvent.click(on);
  };
  const sent = request();
  act(() => send().focus());
  enter(false);
  enter(true);
  await sent.fail(trouble(Reason.Unsure));
  expect(box().getByRole("alert").textContent).toMatch(/The role may be active/);
  enter(true);
  enter(true);
  expect(go.ActivateRole).toHaveBeenCalledOnce();
  expect(box().getByRole("alert").textContent).toMatch(/The role may be active/);
  // Tab still leads on, and once the key has come up, it is a new press.
  expect(fireEvent.keyDown(document.activeElement!, { key: "Tab", code: "Tab", repeat: true })).toBe(true);
  enter(false);
  expect(go.ActivateRole).toHaveBeenCalledTimes(2);
});

test("what Azure has made of one request says nothing about another", async () => {
  const user = await asked();
  for (const change of [() => user.click(pick("Key Vault Administrator")), () => user.selectOptions(time(), "2 hours"), () => user.type(reason(), "x")]) {
    go.ActivateRole.mockResolvedValueOnce(became(Outcome.Waiting, waits));
    await user.click(send());
    await waitFor(() => expect(said()).toBe(waits));
    await change();
    expect(said()).toBe("");
    expect(buttons()).toEqual([["Cancel", ""], ["Activate…", "primary"]]);
  }
  // Nor does the next request start with it.
  go.ActivateRole.mockImplementationOnce(() => new Promise(() => {}));
  await user.click(send());
  expect(said()).toBe("");
  expect(buttons()).toEqual([["Cancel", ""], ["Activating…", "primary"]]);
});

// A second request for the same thing would only tell Azure what it knows, and whoever approves would get it twice.
test.each([
  ["somebody has to approve it", became(Outcome.Waiting, waits)],
  ["Azure has not said yet that the role is active", became(Outcome.Started, started)],
])("a request that Azure has, while %s, is not sent again until the user chooses something else", async (_, outcome) => {
  const user = await asked();
  go.ActivateRole.mockResolvedValue(outcome);
  await user.click(send());
  for (const [i, change] of [() => user.click(pick("Key Vault Administrator")), () => user.selectOptions(time(), "2 hours"), () => user.type(reason(), "x")].entries()) {
    await waitFor(() => expect(said()).toBe(outcome.message));
    // Neither by a click nor by Enter in a field, which sends the form as well.
    await user.click(send());
    await user.click(reason());
    await user.keyboard("{Enter}");
    expect(go.ActivateRole).toHaveBeenCalledTimes(i + 1);
    expect(said()).toBe(outcome.message);
    await change();
    expect(send().getAttribute("aria-disabled")).toBe("false");
    await user.click(send());
    expect(go.ActivateRole).toHaveBeenCalledTimes(i + 2);
  }
});

// What Azure has is the request as it was sent. A change that is taken back makes it that request again.
test("a request that Azure has is not sent again by a change that is taken back", async () => {
  const user = await asked();
  go.ActivateRole.mockResolvedValue(became(Outcome.Waiting, waits));
  await user.type(reason(), "on call");
  await user.click(send());
  await waitFor(() => expect(said()).toBe(waits));
  for (const [change, back] of [
    [() => user.type(reason(), "x"), () => user.type(reason(), "{Backspace}")],
    [() => user.selectOptions(time(), "2 hours"), () => user.selectOptions(time(), "1 hour")],
    [() => user.click(pick("Key Vault Administrator")), () => user.click(pick("Key Vault Secrets User"))],
  ]) {
    await change();
    expect(said()).toBe("");
    expect(buttons()).toEqual([["Cancel", ""], ["Activate…", "primary"]]);
    expect(send().getAttribute("aria-disabled")).toBe("false");
    await back();
    expect(said()).toBe(waits);
    expect(buttons()).toEqual([["Activate…", ""], ["Done", "primary"]]);
    expect(send().getAttribute("aria-disabled")).toBe("true");
    await user.click(send());
    expect(go.ActivateRole).toHaveBeenCalledOnce();
  }
  // The keyboard stays with whoever types: the button that comes back does not take it.
  await user.type(reason(), "x{Backspace}");
  expect(document.activeElement).toBe(reason());
  await user.keyboard("{Enter}");
  expect(go.ActivateRole).toHaveBeenCalledOnce();
});

const another = "The role that was chosen is not offered any more. Check which one is chosen, then activate it.";

// The role that is chosen is what Go's question will be about. Nobody may find another one there unawares.
test("when the chosen role is not offered any more after the vault was read again, the dialog says that another one is chosen", async () => {
  const { user, end } = await meanwhile[0][1]();
  await user.click(await offer());
  expect(chosen()).toEqual(["Key Vault Administrator"]);
  await user.type(reason(), "on call");
  const crypto = role("Key Vault Crypto User", { handle: "Kk55Ll", reads: [Kind.Key] });
  const officer = role("Key Vault Crypto Officer", { handle: "Oo44Pp", place: Place.InSubscription, where: wide.where, reads: [Kind.Key] });
  go.EligibleRoles.mockResolvedValue({ roles: [crypto, officer], problem: null });
  await end();
  await waitFor(() => expect(said()).toBe(another));
  expect(chosen()).toEqual(["Key Vault Crypto User"]);
  expect([time().value, reason().value]).toEqual(["60", "on call"]);
  expect(send().getAttribute("aria-disabled")).toBe("false");
  // Once the user has chosen, it is their choice.
  await user.click(pick("Key Vault Crypto Officer"));
  expect(said()).toBe("");
  await user.click(pick("Key Vault Crypto User"));
  expect(said()).toBe("");
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Kk55Ll", 60, "on call"]);
});

// Azure has the request for the role that was chosen then. It says nothing about the one that is chosen now.
test.each([
  ["another role", role("Key Vault Crypto User", { handle: "Kk55Ll", reads: [Kind.Key] })],
  ["the same role for another place", { ...wide, handle: "Kk55Ll", place: Place.InGroup, where: "the whole resource group rg-payments" }],
])("a request that Azure has does not keep the only role that is left from being asked for: %s", async (_, left) => {
  const { user, end } = await meanwhile[0][1]();
  await user.click(await offer());
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Waiting, waits));
  await user.click(send());
  await waitFor(() => expect(said()).toBe(waits));
  expect(send().getAttribute("aria-disabled")).toBe("true");
  go.EligibleRoles.mockResolvedValue({ roles: [left], problem: null }); // the other one is active by now
  await end();
  await waitFor(() => expect(said()).toBe(another));
  expect(chosen()).toEqual([left.name]);
  expect(send().getAttribute("aria-disabled")).toBe("false");
  expect(buttons()).toEqual([["Cancel", ""], ["Activate…", "primary"]]);
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Kk55Ll", 60, ""]);
});

test("a time that Azure does not give is said at the time, where the keyboard goes", async () => {
  const user = await asked();
  await user.click(pick("Key Vault Administrator"));
  await user.selectOptions(time(), "8 hours");
  await user.type(reason(), "on call");
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Refused, tooLong, Refusal.TooLong));
  await user.click(send());
  await waitFor(() => expect(document.activeElement).toBe(time()));
  // A screen reader says it with the field that the keyboard is on now.
  expect(box().getByRole("combobox", { description: tooLong })).toBe(time());
  expect(box().getAllByText(tooLong)).toHaveLength(1);
  expect(said()).toBe("");
  expect(box().queryByRole("alert")).toBeNull();
  expect(box().getByRole("textbox", { description: "Not every role wants one." })).toBe(reason());
  // What was entered stays, and nothing was activated: there is still something to cancel.
  expect([chosen(), time().value, reason().value]).toEqual([["Key Vault Administrator"], "480", "on call"]);
  expect(buttons()).toEqual([["Cancel", ""], ["Activate…", "primary"]]);
  await user.selectOptions(time(), "4 hours");
  expect(box().queryByText(tooLong)).toBeNull();
  expect(time().getAttribute("aria-describedby")).toBeNull();
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "p9XuB2", 240, "on call"]);
});

test("a reason that Azure wants is asked for at the reason, where the keyboard goes", async () => {
  const user = await asked();
  await user.selectOptions(time(), "2 hours");
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Refused, noReason, Refusal.NeedsReason));
  await user.click(send());
  await waitFor(() => expect(document.activeElement).toBe(reason()));
  expect(box().getByRole("textbox", { description: noReason })).toBe(reason());
  expect(box().getAllByText(noReason)).toHaveLength(1);
  expect(said()).toBe("");
  expect(box().queryByRole("alert")).toBeNull();
  expect(time().getAttribute("aria-describedby")).toBeNull();
  expect([chosen(), time().value]).toEqual([["Key Vault Secrets User"], "120"]);
  expect(buttons()).toEqual([["Cancel", ""], ["Activate…", "primary"]]);
  // The user types it right there.
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  await user.keyboard("o");
  expect(box().getByRole("textbox", { description: "Not every role wants one." })).toBe(reason());
  await user.keyboard("n call{Enter}");
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Zk3vQ7", 120, "on call"]);
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

test.each([
  [Refusal.NeedsTicket, "Azure wants a ticket number for this role, and Strongroom cannot send one. Activate the role in the Azure portal."],
  [Refusal.SecondFactor, "Azure wants you to sign in again with a second factor for this role. Strongroom cannot do that step, but the Azure portal can: activate the role there."],
  [Refusal.Denied, "Azure says that the request was denied. Ask whoever approves this role."],
  [Refusal.NotEligible, "Azure says that you are not eligible for this role any more. Ask whoever gave it to you."],
  ["invented-later" as Refusal, "Azure said no to the request."],
])("a no that the user can do nothing about here is said in Go's words, and the form stays as it is: %s", async (refusal, message) => {
  const user = await asked();
  const tries = go.Items.mock.calls.length;
  await user.click(pick("Key Vault Administrator"));
  await user.selectOptions(time(), "2 hours");
  await user.type(reason(), "on call");
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Refused, message, refusal));
  await user.click(send());
  await waitFor(() => expect(said()).toBe(message));
  expect(box().getAllByText(message)).toHaveLength(1);
  expect(box().queryByRole("alert")).toBeNull();
  // The keyboard stays where it was, and so does what was entered. Nothing was activated.
  expect(document.activeElement).toBe(send());
  expect([chosen(), time().value, reason().value]).toEqual([["Key Vault Administrator"], "120", "on call"]);
  expect(time().closest("fieldset")!.disabled).toBe(false);
  expect(time().getAttribute("aria-describedby")).toBeNull();
  expect(box().getByRole("textbox", { description: "Not every role wants one." })).toBe(reason());
  expect(buttons()).toEqual([["Cancel", ""], ["Activate…", "primary"]]);
  // The other role may do.
  await user.click(pick("Key Vault Secrets User"));
  expect(said()).toBe("");
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.Items.mock.calls.length).toBe(tries);
});

test("a request that Go or Azure does not take is explained in the dialog, in their words", async () => {
  const user = await asked();
  await user.click(pick("Key Vault Administrator"));
  await user.type(reason(), "   ");
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.Other, { message: "a reason can have up to 500 characters on one line. All of them have to be visible, and spaces alone are no reason" }));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toBe("That did not workA reason can have up to 500 characters on one line. All of them have to be visible, and spaces alone are no reason");
  expect(said()).toBe("");
  expect([chosen(), time().value, reason().value]).toEqual([["Key Vault Administrator"], "60", "   "]);
  expect(send().getAttribute("aria-disabled")).toBe("false");
  // It was about what the user had entered then.
  await user.type(reason(), "on call");
  expect(box().queryByRole("alert")).toBeNull();
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.Other, { message: "another role is being activated. Wait for what Azure says about that one" }));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toMatch(/Another role is being activated\. Wait for what Azure says about that one$/);
  await user.click(send()); // and the next try starts without it
  await waitFor(() => expect(box().queryByRole("alert")).toBeNull());
  expect(go.ActivateRole).toHaveBeenCalledTimes(3);
  // A no has changed nothing, so the vault is not asked again.
  const tries = go.Items.mock.calls.length;
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  await later(1000);
  expect(go.Items.mock.calls.length).toBe(tries);
});

test("without a clear answer the dialog says that the role may be active, and only the vault is asked again", async () => {
  const user = await asked();
  const tries = go.Items.mock.calls.length;
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.Unsure, { message: "the change was sent, but the answer to it did not end in time" }));
  await user.type(reason(), "on call");
  await user.click(send());
  const alert = await box().findByRole("alert");
  expect(alert.textContent).toBe("It is not clear whether that workedThe role may be active. Cancel to see whether the vault opens, which can take Azure some minutes.Detailsthe change was sent, but the answer to it did not end in time");
  expect(within(alert).queryAllByRole("button")).toEqual([]);
  // Nothing is sent again by itself, and the vault stays as it is behind the dialog.
  await later(30_000);
  expect(go.ActivateRole).toHaveBeenCalledOnce();
  expect(go.Items.mock.calls.length).toBe(tries);
  expect(reason().value).toBe("on call");
  // The role may be active whatever the user does next.
  await user.type(reason(), " tonight");
  expect(box().queryByRole("alert")).toBeNull();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.Items.mock.calls.length).toBeGreaterThan(tries); // only the vault knows
  expect(screen.queryByText(/Waiting for Azure to let you in/)).toBeNull(); // and nobody knows that it will open
  expect(await offer()).toBeTruthy();
  expect(go.EligibleRoles).toHaveBeenCalledTimes(2); // for what the vault says now
});

// Go's own no comes with its reason. A call that ends otherwise, as when Go has crashed, may have sent the request.
test("a request that ends without an answer of Go's is not clear either, and the vault is asked when the dialog closes", async () => {
  const user = await asked();
  const tries = go.Items.mock.calls.length;
  go.ActivateRole.mockRejectedValueOnce(new Error("the call did not come back"));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toBe(
    "It is not clear whether that workedThe role may be active. Cancel to see whether the vault opens, which can take Azure some minutes.Detailsthe call did not come back",
  );
  expect(go.Items.mock.calls.length).toBe(tries);
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.Items.mock.calls.length).toBeGreaterThan(tries); // only the vault knows
  expect(screen.queryByText(/Waiting for Azure to let you in/)).toBeNull();
});

// The role of the first request may be active, whatever Azure makes of the next one.
test("after an answer that was not clear, the vault is asked when the dialog closes, also if a later request got a clear answer", async () => {
  const user = await asked();
  const tries = go.Items.mock.calls.length;
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(send());
  await box().findByRole("alert");
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Waiting, waits));
  await user.click(pick("Key Vault Administrator"));
  await user.click(send());
  await waitFor(() => expect(said()).toBe(waits));
  expect(go.Items.mock.calls.length).toBe(tries);
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.Items.mock.calls.length).toBeGreaterThan(tries); // only the vault knows
});

// What comes of a later request says nothing about the one before it: that role may be active all the same.
test("after an answer that was not clear, the vault is asked when the dialog closes, also if Azure has refused a request since", async () => {
  const user = await asked();
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toMatch(/The role may be active/);
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.NotAllowed));
  await user.click(send());
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/^Azure does not let you activate this role/));
  const reads = go.Items.mock.calls.length;
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads);
});

test("an unclear answer that something on the network gave says so, and Escape asks the vault as well", async () => {
  const user = await asked();
  const tries = go.Items.mock.calls.length;
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.Unsure, { message: "the answer was 502 Bad Gateway", intercepted: true }));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toMatch(/^It is not clear whether that workedSomething on your network answered instead of Azure\. The role may be active\. Cancel to see whether the vault opens/);
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(true);
  dialog.close();
  fireEvent(dialog, new Event("close"));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.Items.mock.calls.length).toBeGreaterThan(tries);
});

const lookedAgain = "Strongroom has looked for the roles again, because it did not know this one any more. Check which one is chosen, then activate it.";

/** forgotten has Go not know the role that the user asks for, and holds back what it finds when it looks again. */
async function forgotten() {
  const user = await asked();
  await user.click(pick("Key Vault Administrator"));
  await user.selectOptions(time(), "2 hours");
  await user.type(reason(), "on call");
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.UnknownRole)); // Go's reason tells, whatever its sentence is
  let answer!: (found: Eligibility) => void;
  let fail!: (e: Error) => void;
  go.EligibleRoles.mockImplementationOnce(() => new Promise((resolve, reject) => ([answer, fail] = [resolve, reject])));
  await user.click(send());
  await waitFor(() => expect(said()).toBe("Looking for the roles again…"));
  return { user, answer: (found: Eligibility) => act(async () => answer(found)), fail: (e: Error) => act(async () => fail(e)) };
}

test("a role that Go does not know any more has the roles read again, and the dialog says so", async () => {
  const { user, answer } = await forgotten();
  expect(go.EligibleRoles.mock.calls).toEqual([["payments-prod"], ["payments-prod"]]);
  expect(box().queryByRole("alert")).toBeNull(); // the window does what Go's sentence asks for
  // Until Go has looked, there is nothing to ask for.
  expect(time().closest("fieldset")!.disabled).toBe(true);
  expect(send().getAttribute("aria-disabled")).toBe("true");
  await user.click(send());
  expect(go.ActivateRole).toHaveBeenCalledOnce();
  // Go has made up something new to stand for each role. The same role for less, and another one for as much, are other roles.
  const nearer = role(wide.name, { handle: "Ee33Ff", place: Place.InGroup, where: "the whole resource group rg-payments" });
  const other = role("Key Vault Reader", { handle: "Gg44Hh", place: wide.place, where: wide.where });
  await answer({ roles: [{ ...narrow, handle: "Aa11Bb" }, nearer, other, { ...wide, handle: "Cc22Dd" }], problem: null });
  expect(said()).toBe(lookedAgain);
  expect(time().closest("fieldset")!.disabled).toBe(false);
  expect([chosen(), time().value, reason().value]).toEqual([["Key Vault Administrator"], "120", "on call"]);
  expect(box().getAllByRole<HTMLInputElement>("radio").map((r) => r.checked)).toEqual([false, false, false, true]);
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Cc22Dd", 120, "on call"]);
  expect(go.EligibleRoles).toHaveBeenCalledTimes(2);
  await waitFor(() => expect(said()).toBe(""));
  // The refusal offers what Go knows now.
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await user.click(await offer());
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Aa11Bb", 60, ""]);
});

// Only Go's own reason has the roles read again: what a sentence says can be anybody's words.
test("a no that only reads like Go's no to a role that it does not know is explained, and the roles are not read again", async () => {
  const user = await asked();
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.Other, { message: "Strongroom has not found this role for payments-prod. Look for the roles again" }));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toBe("That did not workStrongroom has not found this role for payments-prod. Look for the roles again");
  expect(said()).toBe("");
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
});

test("if the role is not among those that Go finds then, another one is chosen, and the dialog says to check", async () => {
  const { user, answer } = await forgotten();
  const reader = role("Key Vault Reader", { handle: "Ee33Ff" });
  await answer({ roles: [reader, { ...narrow, handle: "Aa11Bb" }], problem: null });
  expect(said()).toBe(lookedAgain);
  expect(chosen()).toEqual(["Key Vault Reader"]);
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Ee33Ff", 120, "on call"]);
});

// The first role is chosen until the user chooses, and it may not be the first one any more when the roles are read again.
test("the role that the dialog showed as chosen stays the chosen one when the roles are read again, also if the user never chose it", async () => {
  const reader = role("Key Vault Reader", { handle: "Ee33Ff" });
  const user = await asked();
  expect(chosen()).toEqual(["Key Vault Secrets User"]);
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.UnknownRole));
  go.EligibleRoles.mockResolvedValue({ roles: [reader, { ...narrow, handle: "Aa11Bb" }, wide], problem: null });
  await user.click(send());
  await waitFor(() => expect(said()).toBe(lookedAgain));
  expect(chosen()).toEqual(["Key Vault Secrets User"]);
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Aa11Bb", 60, ""]);
});

// The window draws when it gets to it, and Go can have answered by then. The dialog alone shows that: here what Go
// finds is there as soon as it is asked for, so nothing is ever drawn while the roles are being read.
test("roles that Go has found again before anybody saw them being read are offered, and the dialog says to check", async () => {
  const anew: Eligibility = { roles: [role("Key Vault Reader", { handle: "Ee33Ff" }), { ...narrow, handle: "Aa11Bb" }, wide], problem: null };
  function Alone() {
    const [value, setValue] = useState<Eligibility>({ roles: [narrow, wide], problem: null });
    const found = { value, busy: false, reload: () => setValue(anew) };
    const app = { session: { connection: 1 }, gone: { at: 0 } } as unknown as App;
    return createElement(AppContext.Provider, { value: app }, createElement(ActivateDialog, { vault: "payments-prod", found, secrets: true, values: false, hold: () => {}, active: () => {}, close: () => {} }));
  }
  render(createElement(Alone));
  const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
  expect(chosen()).toEqual(["Key Vault Secrets User"]);
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.UnknownRole));
  await user.click(send());
  await waitFor(() => expect(time().closest("fieldset")!.disabled).toBe(false));
  expect(said()).toBe(lookedAgain);
  expect(chosen()).toEqual(["Key Vault Secrets User"]);
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Aa11Bb", 60, ""]);
});

test("nor does the chosen role change under somebody who has not sent anything yet, when the vault is read again", async () => {
  const { user, end } = await meanwhile[0][1]();
  await user.click(await offer());
  expect(chosen()).toEqual(["Key Vault Administrator"]);
  go.EligibleRoles.mockResolvedValue({ roles: [role("Key Vault Crypto User", { handle: "Kk55Ll", reads: [Kind.Key] }), { ...wide, handle: "Cc22Dd" }], problem: null });
  await end();
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(2));
  await waitFor(() => expect(send().getAttribute("aria-disabled")).toBe("false"));
  expect(chosen()).toEqual(["Key Vault Administrator"]);
  expect(said()).toBe(""); // it is the role that was chosen, so there is nothing to check
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Cc22Dd", 60, ""]);
});

test("if Go finds no role then, there is nothing to activate, and the refusal does not offer it any more", async () => {
  const { user, answer } = await forgotten();
  await answer({ roles: [], problem: null });
  expect(said()).toBe(noneLeft);
  expect(box().queryAllByRole("radio")).toEqual([]);
  expect(time().closest("fieldset")!.disabled).toBe(true);
  expect(send().getAttribute("aria-disabled")).toBe("true");
  await user.click(send());
  expect(go.ActivateRole).toHaveBeenCalledOnce();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(ways()).toEqual(["Give yourself access", "Try again"]);
});

// Go is only asked for the roles of a vault that refuses for lack of one. Nobody waits for an answer that does not come.
test("if Go does not know the role any more and the vault has opened since, the dialog does not go on looking for roles", async () => {
  const { user, end } = await meanwhile[0][1]();
  await user.click(await offer());
  const sent = request();
  await user.click(send());
  keeps({}); // somebody else may have given the user a role by then
  await end();
  await later(500);
  await sent.fail(trouble(Reason.UnknownRole));
  await later(500);
  expect(said()).toBe(notKept);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

// Go begins to look a moment after its no. The roles that the dialog has until then are the ones that Go does not know.
test("between Go's no to a role that it does not know and its look for the roles, there is nothing to send", async () => {
  const user = await asked();
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.UnknownRole));
  go.EligibleRoles.mockImplementationOnce(() => new Promise(() => {}));
  const was: (string | null)[] = [];
  const watch = new MutationObserver((changes) => was.push(...changes.map((c) => c.oldValue)));
  watch.observe(send(), { attributes: true, attributeFilter: ["aria-disabled"], attributeOldValue: true });
  await user.click(send());
  await waitFor(() => expect(said()).toBe("Looking for the roles again…"));
  was.push(...watch.takeRecords().map((c) => c.oldValue));
  watch.disconnect();
  expect(was).toEqual(["false"]); // the button went off when the request was sent, and has not come on since
});

// The refusal still offers the roles that Go is about to forget, so the dialog can be opened again meanwhile.
test("a dialog that is opened while Go looks for the roles says that Go is looking, and waits for what it finds", async () => {
  const { user, answer } = await forgotten();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  await user.click(await offer());
  expect(said()).toBe("Looking for the roles again…");
  expect(send().getAttribute("aria-disabled")).toBe("true");
  await answer({ roles: [{ ...narrow, handle: "Aa11Bb" }], problem: null });
  expect(said()).toBe(""); // nobody has asked this dialog for a role yet
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Aa11Bb", 60, ""]);
});

test("if Go cannot look for the roles then, the dialog says why and tries again", async () => {
  const { user, fail } = await forgotten();
  await fail(trouble(Reason.Unreachable));
  const alert = box().getByRole("alert");
  expect(alert.textContent).toMatch(/^No answer from AzureCheck your connection, then try again\./);
  expect(said()).toBe("");
  expect(send().getAttribute("aria-disabled")).toBe("true");
  await user.click(within(alert).getByRole("button", { name: "Try again" }));
  expect(document.activeElement).toBe(send()); // the button that had the keyboard goes away with what it was about
  await waitFor(() => expect(said()).toBe(lookedAgain));
  expect(document.activeElement).toBe(send());
  expect(go.EligibleRoles).toHaveBeenCalledTimes(3);
  expect(box().queryByRole("alert")).toBeNull();
  expect([chosen(), time().value, reason().value]).toEqual([["Key Vault Administrator"], "120", "on call"]);
  expect(send().getAttribute("aria-disabled")).toBe("false");
});

// The dialog can be longer than the window, and its buttons stay over what is below the fields.
test("what comes of a request is brought into view, and so is what went wrong", async () => {
  const seen: Element[] = [];
  const scroll = vi.spyOn(Element.prototype, "scrollIntoView").mockImplementation(function (this: Element) {
    seen.push(this);
  });
  const shown = () => seen.splice(0).map((e) => e.textContent);
  const user = await asked();
  shown(); // the vault's tab and what else came into view until here
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.NotAllowed));
  await user.click(send());
  expect(shown()).toEqual([(await box().findByRole("alert")).textContent]);
  expect(scroll).toHaveBeenLastCalledWith({ block: "nearest" });
  const denied = "Azure says that the request was denied. Ask whoever approves this role.";
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Refused, denied, Refusal.Denied));
  await user.click(send());
  await waitFor(() => expect(said()).toBe(denied));
  expect(shown()).toEqual([denied]);
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Waiting, waits));
  await user.click(send());
  await waitFor(() => expect(said()).toBe(waits));
  expect(shown()).toEqual([waits]);
  // Go does not know the role any more, and cannot look for the roles.
  await user.type(reason(), "x");
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.UnknownRole));
  go.EligibleRoles.mockRejectedValueOnce(trouble(Reason.Unreachable));
  await user.click(send());
  const alert = await box().findByRole("alert");
  expect(shown()).toEqual(["Looking for the roles again…", alert.textContent]); // and never that Go has looked, before it has
  await user.click(within(alert).getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(said()).toBe(lookedAgain));
  expect(shown()).toEqual(["Looking for the roles again…", lookedAgain]);
});

// Azure's management answers a look for the roles as well.
test("a look for the roles that Azure slows down is explained for Azure, and not for the vault", async () => {
  const { fail } = await forgotten();
  await fail(trouble(Reason.Throttled));
  expect(box().getByRole("alert").textContent).toBe("Azure asks you to slow downAzure is getting too many requests. Wait a few seconds, then try again.Try againDetailsazure says throttled");
});

// Go only activates a role for a vault that Azure lists, and the window knows what Azure lists from the list of vaults.
test("if the list of vaults cannot be read any more while the dialog is open, the dialog says that, and not that there is no role", async () => {
  const user = await asked();
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.SignIn, { message: "Azure asks for more proof that it is you", signIn: "what-go-made-up" }));
  await user.click(send());
  go.Vaults.mockRejectedValue(trouble(Reason.Unreachable));
  await user.click(within(await box().findByRole("alert")).getByRole("button", { name: "Sign in" }));
  await waitFor(() => expect(said()).toBe(noVaults));
  expect(box().queryAllByRole("radio")).toEqual([]);
  expect(send().getAttribute("aria-disabled")).toBe("true");
  await user.click(send());
  expect(go.ActivateRole).toHaveBeenCalledOnce();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

test("if Azure does not list the vault any more while the dialog is open, the dialog says that there is no role", async () => {
  const user = await asked();
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.SignIn, { message: "Azure asks for more proof that it is you", signIn: "what-go-made-up" }));
  await user.click(send());
  go.Vaults.mockResolvedValue([vault("web-prod", "Production")]);
  await user.click(within(await box().findByRole("alert")).getByRole("button", { name: "Sign in" }));
  await waitFor(() => expect(said()).toBe(noneLeft));
  expect(box().queryAllByRole("radio")).toEqual([]);
  expect(send().getAttribute("aria-disabled")).toBe("true");
});

test("where Azure wants a new sign-in for the request, the dialog offers it, and nothing is sent by itself afterwards", async () => {
  const user = await asked();
  await user.click(pick("Key Vault Administrator"));
  await user.type(reason(), "on call");
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.SignIn, { message: "Azure asks for more proof that it is you", signIn: "what-go-made-up" }));
  await user.click(send());
  const alert = await box().findByRole("alert");
  expect(alert.textContent).toBe("Azure wants you to sign inAzure asks for more proof that it is youSign in");
  let enter!: () => void;
  go.SignIn.mockImplementationOnce(() => new Promise((resolve) => (enter = () => resolve(next(ada)))));
  await user.click(within(alert).getByRole("button", { name: "Sign in" }));
  expect(go.SignIn).toHaveBeenCalledExactlyOnceWith("what-go-made-up");
  expect(screen.getAllByRole("dialog")).toHaveLength(2);
  // Go has forgotten the roles of the session before. The vault is read again, and its roles for what it says then.
  go.EligibleRoles.mockResolvedValue({ roles: [{ ...narrow, handle: "Aa11Bb" }, { ...wide, handle: "Cc22Dd" }], problem: null });
  await act(async () => enter());
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(2));
  await waitFor(() => expect(send().getAttribute("aria-disabled")).toBe("false"));
  // The dialog is still there with what the user has entered, and without what the sign-in was for.
  expect(screen.getAllByRole("dialog")).toHaveLength(1);
  expect(box().queryByRole("alert")).toBeNull();
  expect([chosen(), time().value, reason().value]).toEqual([["Key Vault Administrator"], "60", "on call"]);
  await later(30_000);
  expect(go.ActivateRole).toHaveBeenCalledOnce();
  await user.click(send());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Cc22Dd", 60, "on call"]);
});

// Azure's management answers a request, not the vault, so nothing is said that only a vault could say.
test.each([
  [Reason.NotAllowed, /^Azure does not let you activate this roleAsk whoever gave it to you\.Detailsazure says not-allowed$/],
  [Reason.NotFound, /^It is not there any moreSomebody may have taken the role away, or removed what it is for\. Cancel, then try the vault again\.Detailsazure says not-found$/],
  [Reason.Throttled, /^Azure asks you to slow downAzure is getting too many requests\. Wait a few seconds, then try again\.Detailsazure says throttled$/],
  [Reason.Unreachable, /^No answer from AzureCheck your connection, then try again\.Detailsazure says unreachable$/],
])("what stops a request is explained for a request, and not for a vault: %s", async (stopped, text) => {
  const user = await asked();
  go.ActivateRole.mockRejectedValueOnce(trouble(stopped));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toMatch(text);
});

// A role such as Key Vault Reader lists the secrets and reads no value. The vault is open then, and only a value
// that is asked for says that a role is missing.
const details = () => within(screen.getByRole("region", { name: "db-password" }));
const show = (user: Awaited<ReturnType<typeof open>>) => user.click(details().getByRole("button", { name: "Show value" }));
/** offers lists the roles that the dialog has. */
const offers = () => box().getAllByRole("radio").map((r) => r.closest("label")!.querySelector("bdi")!.textContent);
// What a value that is refused for lack of a role says without anything to activate, as it always has.
const lacks =
  "You don't have access to thisThe vault uses Azure roles, and none of yours allows this. Ask someone who manages it for the role Key Vault Secrets User, or Key Vault Reader if you only need the names. A new role can take ten minutes to work.";
const azures = "Detailsazure says no-role";
const forValues = "You can activate a role that reads the values of secrets in payments-prod for a time.";
const then = " Show or copy the value again then. Strongroom does not read it by itself.";
const notYet = "Azure does not let you read this value yetA new role can take up to ten minutes until it works. Try again in a little while.";
const noneForValues = "There is no role to activate for the values in payments-prod any more.";

/** closed opens a secret of a vault that lists everything and refuses the values for lack of a role, with these to activate, and asks for the value. */
async function closed(roles: EligibleRole[] = [names, narrow, wide], problem: Problem | null = null) {
  go.Reveal.mockRejectedValue(trouble(Reason.NoRole));
  go.EligibleRoles.mockResolvedValue({ roles, problem });
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  return user;
}

test("a value that is refused for lack of a role offers a role that reads values, and Go is asked once", async () => {
  // Go has none like the second one: what reads the values of secrets lists them. The window takes Go's word for both.
  const getter = role("Getter", { handle: "Gg11Hh", reads: [Kind.Key], values: true });
  const user = await closed([names, getter, narrow, wide]);
  await offer();
  const alert = details().getByRole("alert");
  expect(alert.textContent).toBe(`${lacks}${forValues}Activate a role…${azures}`);
  expect(within(alert).getAllByRole("button").map((b) => [b.textContent, b.className])).toEqual([["Activate a role…", "primary"]]);
  expect(go.EligibleRoles).toHaveBeenCalledExactlyOnceWith("payments-prod");
  expect(rows()).toHaveLength(5); // the vault is as open as it was
  // Asking again is refused again. Go has said what there is for the vault as it was read.
  await show(user);
  await offer();
  expect(go.Reveal).toHaveBeenCalledTimes(2);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  // The dialog is the one of the vault, with the roles that read values and the narrowest of them chosen.
  await user.click(await offer());
  expect(box().getByRole("heading").textContent).toBe("Activate a role for payments-prod");
  expect(offers()).toEqual(["Key Vault Secrets User", "Key Vault Administrator"]);
  expect(chosen()).toEqual(["Key Vault Secrets User"]);
  // The vault refuses nothing, and the dialog stays all the same.
  await later(30_000);
  await user.type(reason(), "on call");
  await user.click(send());
  expect(go.ActivateRole.mock.calls).toEqual([["payments-prod", "Zk3vQ7", 60, "on call"]]);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
});

test.each<[string, () => void]>([
  ["has none", () => go.EligibleRoles.mockResolvedValue({ roles: [], problem: null })],
  ["has none that reads values", () => go.EligibleRoles.mockResolvedValue({ roles: [names, role("Key Vault Crypto User", { handle: "Kk55Ll", reads: [Kind.Key, Kind.Certificate] })], problem: null })],
  ["has none and Go says why", () => go.EligibleRoles.mockResolvedValue({ roles: [], problem: trouble(Reason.Other, { message: "Strongroom leaves out a role that Azure gives you with a condition" }).cause as Problem })],
  ["has not answered", () => go.EligibleRoles.mockImplementation(() => new Promise(() => {}))],
  ["cannot be asked", () => go.EligibleRoles.mockRejectedValue(trouble(Reason.Unreachable))],
])("the refusal of a value stays as it is where Azure %s", async (_, answer) => {
  go.Reveal.mockRejectedValue(trouble(Reason.NoRole));
  answer();
  const user = await open("payments-prod", "db-password");
  await show(user);
  const alert = await details().findByRole("alert");
  await later(1000);
  expect(go.EligibleRoles).toHaveBeenCalledExactlyOnceWith("payments-prod");
  expect(alert.textContent).toBe(lacks + azures);
  expect(within(alert).queryAllByRole("button")).toEqual([]);
  // Nothing else has gone wrong, and nothing waits: this was only a look.
  expect(screen.getAllByRole("alert")).toEqual([alert]);
  expect(panel().getByRole("status").textContent).toBe("");
  expect(screen.queryByRole("button", { name: "Dismiss" })).toBeNull();
  expect(rows()).toHaveLength(5);
});

test("Go is only asked for roles where a listed vault refuses a value for lack of a role", async () => {
  const user = await open("payments-prod", "db-password");
  for (const problem of [trouble(Reason.NoPolicy), trouble(Reason.Firewall, { address: "203.0.113.7", public: true }), trouble(Reason.Disabled), trouble(Reason.Throttled), trouble(Reason.Unreachable)]) {
    go.Reveal.mockRejectedValue(problem);
    await show(user);
    await details().findByRole("alert");
    await later(1000);
  }
  expect(go.EligibleRoles).not.toHaveBeenCalled();
  // Go would not look for a vault that Azure does not list either.
  contents["not-listed"] = [item(Kind.Secret, "db-password")];
  go.Reveal.mockRejectedValue(trouble(Reason.NoRole));
  await user.type(screen.getByRole("searchbox", { name: "Find a vault" }), "not-listed{Enter}");
  const other = within(await screen.findByRole("tabpanel", { name: "not-listed" }));
  await user.click(await other.findByRole("row", { name: /^db-password\b/ }));
  await user.click(await other.findByRole("button", { name: "Show value" }));
  expect((await other.findByRole("alert")).textContent).toBe(lacks + azures);
  await later(1000);
  expect(go.EligibleRoles).not.toHaveBeenCalled();
});

// The vault is read again whenever the user asks for that. Only a refusal that is on screen has Go look for roles.
test("Go is not asked for roles again once the details do not say any more that a value is refused", async () => {
  const user = await closed([wide]);
  await offer();
  await user.click(await screen.findByRole("row", { name: /^api-token\b/ }));
  await user.keyboard("{F5}");
  await later(1000);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(read(Kind.Secret)).toBe(2);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
});

test.each([
  ["Azure says that the role is active", became(Outcome.Active, active)],
  ["Azure says that it was active already", became(Outcome.Refused, already, Refusal.AlreadyActive)],
])("when %s for the values, the window says so, and no value comes by itself", async (_, outcome) => {
  const user = await closed();
  const told = panel().getByRole("status");
  const heard: string[] = [];
  const watch = new MutationObserver(() => heard.push(told.textContent!));
  watch.observe(told, { subtree: true, childList: true, characterData: true });
  await user.click(await offer());
  const before = go.Items.mock.calls.length;
  go.ActivateRole.mockResolvedValueOnce(outcome);
  go.EligibleRoles.mockResolvedValue({ roles: [wide], problem: null }); // the other one is active now
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  // What Azure refused before says nothing about now, and nothing offers a role as if none were active.
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(screen.queryByRole("button", { name: "Activate a role…" })).toBeNull();
  // Go's words, and what is left to do. Who cannot see hears them as well.
  expect(told.textContent).toBe(outcome.message + then);
  // The value is the user's to ask for, however long anybody waits.
  for (let i = 0; i < 70; i++) await later(10_100);
  expect(go.Reveal).toHaveBeenCalledOnce();
  expect(go.Copy).not.toHaveBeenCalled();
  expect(details().getByRole("img", { name: "Hidden value" })).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
  // The vault was read again once, as after every role. Its list was open and stays, so nothing waits, and nobody
  // hears that something has opened.
  expect(go.Items.mock.calls.length).toBe(before + 3);
  expect(rows()).toHaveLength(5);
  watch.disconnect();
  expect(heard.filter((said) => said !== outcome.message + then)).toEqual([]);
  expect(go.EligibleRoles).toHaveBeenCalledOnce(); // nothing says that a role is missing
});

test("while a role that reads values is on its way, a value that Azure still refuses says so, and Go is not asked for roles", async () => {
  const user = await closed();
  await user.click(await offer());
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  go.EligibleRoles.mockResolvedValue({ roles: [wide], problem: null });
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(60_000);
  await show(user);
  const alert = await details().findByRole("alert");
  expect(alert.textContent).toBe(notYet + azures);
  expect(within(alert).queryAllByRole("button")).toEqual([]);
  await later(1000);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  // That is what this refusal says for as long as it is there, also when the ten minutes are over: nobody has
  // asked Azure since.
  for (let i = 0; i < 60; i++) await later(10_100);
  expect(details().getByRole("alert").textContent).toBe(notYet + azures);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  expect(go.Reveal).toHaveBeenCalledTimes(2);
  // A refusal after that is one as any other, with what there is to activate then.
  await show(user);
  await offer();
  expect(details().getByRole("alert").textContent).toBe(`${lacks}${forValues}Activate a role…${azures}`);
  expect(go.EligibleRoles).toHaveBeenCalledTimes(2);
  await user.click(await offer());
  expect(offers()).toEqual(["Key Vault Administrator"]);
});

// A role is active for its time, and a refusal can stay on screen for longer than that.
test("what a refusal says while a role is on its way stays true when the time of that role is over", async () => {
  const user = await closed([narrow]);
  await user.click(await offer());
  await user.selectOptions(time(), "30 minutes");
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Zk3vQ7", 30, ""]);
  await show(user);
  await details().findByRole("alert");
  for (let i = 0; i < 31; i++) await later(60_000);
  // It says what Azure has refused and what a new role can take, and nothing about a role that the user has.
  expect(details().getByRole("alert").textContent).toBe(notYet + azures);
  expect(details().getByRole("alert").textContent).not.toMatch(/active|you have/i);
});

/** readsSoon opens a secret whose value is refused for lack of a role, and activates the first of these roles for it. */
async function readsSoon(roles?: EligibleRole[]) {
  const user = await closed(roles);
  await user.click(await offer());
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  go.EligibleRoles.mockResolvedValue({ roles: [wide], problem: null });
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  return user;
}

/** again opens the secret anew and asks for its value. */
async function again(user: Awaited<ReturnType<typeof open>>) {
  await user.click(await screen.findByRole("button", { name: "payments-prod" }));
  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  await show(user);
  return (await details().findByRole("alert")).textContent;
}

// The role is the user's, whatever becomes of the tab.
test("a vault that is closed and opened again in the ten minutes still knows that a role for its values is on its way", async () => {
  const user = await readsSoon();
  await user.keyboard("{Control>}w{/Control}");
  expect(screen.queryByRole("tab", { name: "payments-prod" })).toBeNull();
  expect(await again(user)).toBe(notYet + azures);
  await later(1000);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  // After the ten minutes, a refusal is one as any other.
  for (let i = 0; i < 60; i++) await later(10_100);
  await show(user);
  await offer();
  expect(details().getByRole("alert").textContent).toBe(`${lacks}${forValues}Activate a role…${azures}`);
});

// Whoever signs in next has not got that role, and a vault of another tenant can have the same name.
test.each<[string, (user: Awaited<ReturnType<typeof open>>) => Promise<void>]>([
  [
    "somebody signs out and in again",
    async (user) => {
      await user.click(screen.getByRole("button", { name: "Settings" }));
      await user.click(await screen.findByRole("button", { name: "Sign out" }));
      await user.click(await screen.findByRole("button", { name: "Use the Azure CLI" }));
    },
  ],
  [
    "the session changes to another account",
    async (user) => {
      go.Items.mockRejectedValue(trouble(Reason.OtherUser));
      await user.keyboard("{F5}");
      go.UseCLI.mockResolvedValue(next({ ...ada, account: "grace@contoso.com" }));
      keeps({});
      await user.click(await screen.findByRole("button", { name: "Continue with that account" }));
      await waitFor(() => expect(screen.queryByRole("tab")).toBeNull());
    },
  ],
  [
    "the tenant changes",
    async (user) => {
      await user.click(screen.getByRole("button", { name: "Contoso (contoso.com)" }));
      await user.click(await screen.findByRole("button", { name: "Fabrikam (fabrikam.com)" }));
      await waitFor(() => expect(screen.queryByRole("tab")).toBeNull());
    },
  ],
])("nobody waits for a role for the values any more when %s", async (_, change) => {
  const user = await readsSoon();
  await change(user);
  await again(user);
  await offer();
  expect(details().getByRole("alert").textContent).toBe(`${lacks}${forValues}Activate a role…${azures}`);
  expect(go.EligibleRoles).toHaveBeenCalledTimes(2);
});

test("once Azure lets the role work, the value comes when it is asked for again", async () => {
  const user = await closed();
  await user.click(await offer());
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await show(user);
  await waitFor(() => expect(details().getByRole("alert").textContent).toBe(notYet + azures));
  go.Reveal.mockResolvedValue("hunter2");
  await later(30_000);
  expect(details().queryByText("hunter2")).toBeNull();
  await show(user);
  expect(await details().findByText("hunter2")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

/** handsBack gives the test a dialog as browsers have it: it takes the keyboard, and gives it back when it closes to what had it before, if that is still there. */
function handsBack() {
  const { showModal, close } = HTMLDialogElement.prototype;
  const had = new WeakMap<HTMLDialogElement, Element | null>();
  HTMLDialogElement.prototype.showModal = function () {
    had.set(this, document.activeElement);
    showModal.call(this);
    this.querySelector<HTMLElement>("input, select, button")?.focus();
  };
  HTMLDialogElement.prototype.close = function () {
    close.call(this);
    const before = had.get(this);
    if (before?.isConnected) (before as HTMLElement).focus();
  };
  onTestFinished(() => void Object.assign(HTMLDialogElement.prototype, { showModal, close }));
}

/** key presses Enter where the keyboard is: a button is pressed when the key goes down, and again and again while it is held. */
const key = (repeat: boolean) => {
  const on = document.activeElement!;
  if (fireEvent.keyDown(on, { key: "Enter", code: "Enter", repeat })) fireEvent.click(on);
};

// The dialog gives the keyboard back to the button that has offered the role, and that button goes with its
// refusal. What is next to it copies and shows the value, and nobody has pressed a key for that.
test.each([
  ["Azure says that the role is active", became(Outcome.Active, active)],
  ["Azure says that it was active already", became(Outcome.Refused, already, Refusal.AlreadyActive)],
])("when %s for the values, the keyboard goes to a button that reads no value, and no key copies or shows one", async (_, outcome) => {
  handsBack();
  await closed();
  const offered = await offer();
  act(() => offered.focus());
  key(false);
  const sent = request();
  act(() => send().focus());
  key(false);
  key(true);
  expect(go.ActivateRole).toHaveBeenCalledOnce();
  await sent.answer(outcome);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(document.activeElement).toBe(panel().getByRole("button", { name: "Refresh" }));
  // The key is still down, and then it is pressed once more.
  const reads = go.Items.mock.calls.length;
  key(true);
  key(false);
  await later(1000);
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads); // the lists were read again, and nothing else
  expect(go.Copy).not.toHaveBeenCalled();
  expect(go.Reveal).toHaveBeenCalledOnce();
  expect(details().getByRole("img", { name: "Hidden value" })).toBeTruthy();
});

test("the keyboard goes there as well when the role was offered where the bar says that a copy is refused", async () => {
  handsBack();
  await uncopied([narrow]);
  const offered = await offer();
  act(() => offered.focus());
  key(false);
  const sent = request();
  act(() => send().focus());
  key(false);
  key(true);
  await sent.answer(became(Outcome.Active, active));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(document.activeElement).toBe(panel().getByRole("button", { name: "Refresh" }));
  key(true);
  key(false);
  await later(1000);
  expect(go.Copy).toHaveBeenCalledOnce();
  expect(go.Reveal).not.toHaveBeenCalled();
});

// A new sign-in draws the value anew. Its refusal goes, and with it the button that the keyboard would come back
// to. The first button of the details is the nearest one that is left, and it opens the browser.
test("a key that is still down after a sign-in from the dialog for the values does not open the portal", async () => {
  handsBack();
  const user = await closed([narrow]);
  const offered = await offer();
  act(() => offered.focus());
  key(false);
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.SignIn, { message: "Azure asks for more proof that it is you", signIn: "what-go-made-up" }));
  await user.click(send());
  await user.click(await box().findByRole("button", { name: "Sign in" }));
  await waitFor(() => expect(screen.getAllByRole("dialog")).toHaveLength(1));
  await later(100);
  const portal = details().getByRole("button", { name: "Open in the Azure portal" });
  expect(document.activeElement).toBe(portal);
  key(true);
  key(true);
  expect(go.OpenPortal).not.toHaveBeenCalled();
  // Once the key has come up, it is a new press.
  key(false);
  expect(go.OpenPortal).toHaveBeenCalledExactlyOnceWith("payments-prod", Kind.Secret, "db-password");
});

// The vault says its own words while it waits for such a role. Once its list is open, a value is another matter.
test("a role that reads values and was activated for the vault is on its way for the values as well", async () => {
  const user = await asked([names, narrow]);
  expect(chosen()).toEqual(["Key Vault Secrets User"]);
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  go.EligibleRoles.mockResolvedValue({ roles: [names], problem: null });
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(panel().getByRole("status").textContent).not.toContain(then); // the secrets come by themselves
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  await later(10_100);
  go.Reveal.mockRejectedValue(trouble(Reason.NoRole));
  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  await show(user);
  expect((await details().findByRole("alert")).textContent).toBe(notYet + azures);
  await later(1000);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
});

// As in the demo: the role for the vault alone shows names, and another one reads the values.
test("a role that shows names and was activated for the vault leaves the values to one that reads them", async () => {
  const user = await asked([names, narrow]);
  await user.click(pick("Key Vault Reader"));
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  go.EligibleRoles.mockResolvedValue({ roles: [{ ...narrow, handle: "Aa11Bb" }], problem: null });
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  keeps({});
  await later(10_100);
  go.Reveal.mockRejectedValue(trouble(Reason.NoRole));
  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  await show(user);
  await offer();
  expect(details().getByRole("alert").textContent).toBe(`${lacks}${forValues}Activate a role…${azures}`);
  expect(go.EligibleRoles).toHaveBeenCalledTimes(2);
  await user.click(await offer());
  expect(offers()).toEqual(["Key Vault Secrets User"]);
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(go.ActivateRole.mock.lastCall).toEqual(["payments-prod", "Aa11Bb", 60, ""]);
  // The secrets wait for the second role now. The vault listed them when that one became active, so nothing says
  // that they have opened. What the first role has opened besides them is open as it was.
  await waitFor(() => expect(panel().getByRole("status").textContent).toBe(`Keys and certificates are open now${active}${then}`));
  expect(go.Reveal).toHaveBeenCalledOnce();
});

// The role opens more than the values, and the vault keeps some of that back.
test("a role for the values that opens more of the vault has the rest waited for, and nobody hears that the secrets have opened", async () => {
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  const user = await closed([narrow, wide]);
  const told = panel().getByRole("status");
  const heard: string[] = [];
  const watch = new MutationObserver(() => heard.push(told.textContent!));
  watch.observe(told, { subtree: true, childList: true, characterData: true });
  await user.click(await offer());
  await user.click(pick("Key Vault Administrator"));
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  expect(told.textContent).toBe(`${active}${then}${active} Keys and certificates are still missing. They come by themselves, as soon as Azure lets you see them.`);
  expect(rows()).toHaveLength(3);
  keeps({});
  await later(10_100);
  expect(rows()).toHaveLength(5);
  watch.disconnect();
  expect(heard.at(-1)).toBe(`Keys and certificates are open now${active}${then}`);
  expect(heard.filter((said) => /secrets are open now|payments-prod is open now/i.test(said))).toEqual([]);
  expect(go.Reveal).toHaveBeenCalledOnce();
});

// The lists on screen can be from a role that has ended since. Azure refuses them as well then, until the new
// role works.
test("a role for the values that is active after an older role has ended has the vault wait for what it opens, which comes by itself", async () => {
  const user = await closed([narrow, wide]);
  await user.click(await offer());
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  go.EligibleRoles.mockResolvedValue({ roles: [wide], problem: null });
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  // The role opens the secrets. The vault waits for them, and says of the rest alone that the user has no access.
  expect(panel().getByRole("status").textContent).toBe(
    `${active}${then}${active} Secrets are still missing. They come by themselves, as soon as Azure lets you see them.Keys and certificates are missing. You don't have access to this.Details`,
  );
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByRole("button", { name: "Activate a role…" })).toBeNull();
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Certificate]: Reason.NoRole });
  await later(10_100);
  expect(rows()).toHaveLength(3);
  // The vault has kept the secrets back meanwhile, so it says that they are open.
  expect(panel().getByRole("status").textContent).toBe(`Secrets are open now${active}${then}Keys and certificates are missing. You don't have access to this.Details`);
  expect(go.Reveal).toHaveBeenCalledOnce();
});

// The roles can be found before all of the vault is read. What is still on its way then has no refusal yet.
test("a kind that is still being read when the request for the values is sent is waited for as well", async () => {
  const refusals: (() => void)[] = [];
  go.Items.mockImplementation(async (name, kind) => {
    if (kind === Kind.Key) return new Promise((_, refuse) => refusals.push(() => refuse(trouble(Reason.NoRole))));
    return { items: contents[name].filter((i) => i.kind === kind), next: "" };
  });
  const user = await closed([wide]);
  await user.click(await offer());
  const sent = request();
  await user.click(send());
  keeps({ [Kind.Key]: Reason.NoRole });
  await act(async () => refusals.splice(0).forEach((refuse) => refuse()));
  await sent.answer(became(Outcome.Active, active));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  expect(panel().getByRole("status").textContent).toBe(`${active}${then}${active} Keys are still missing. They come by themselves, as soon as Azure lets you see them.`);
  keeps({});
  await later(10_100);
  expect(rows()).toHaveLength(5);
  expect(panel().getByRole("status").textContent).toBe(`Keys are open now${active}${then}`);
});

// Go's words for such a request say to try the vault again. Where the request was for the values, the vault is
// open, and the value is what to try.
test.each([
  ["somebody has to approve it", became(Outcome.Waiting, waits), "Azure has the request, but somebody has to approve it before the role is active. Ask whoever approves this role, then try the value again."],
  ["Azure has not said more", became(Outcome.Started, started), "Azure has the request, but has not said yet that the role is active. Try the value again in a few minutes."],
])("a request for the values that Azure has, while %s, says to try the value again and leaves the refusal as it is", async (_, outcome, words) => {
  const user = await closed();
  await user.click(await offer());
  go.ActivateRole.mockResolvedValueOnce(outcome);
  await user.click(send());
  await waitFor(() => expect(said()).toBe(words));
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  await later(30_000);
  expect(details().getByRole("alert").textContent).toBe(`${lacks}${forValues}Activate a role…${azures}`);
  expect(panel().getByRole("status").textContent).toBe("");
  expect(go.Reveal).toHaveBeenCalledOnce();
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
});

test("without a clear answer about a role for the values, nothing says that one is active, and Go looks for the roles again", async () => {
  const user = await closed();
  await user.click(await offer());
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.Unsure, { message: "the change was sent, but the answer to it did not end in time" }));
  await user.click(send());
  // The vault is open, so there is nothing to see of it: the value is what to try.
  expect((await box().findByRole("alert")).textContent).toBe(
    "It is not clear whether that workedThe role may be active. Cancel, then try the value again in a few minutes.Detailsthe change was sent, but the answer to it did not end in time",
  );
  const reads = go.Items.mock.calls.length;
  go.EligibleRoles.mockResolvedValue({ roles: [{ ...narrow, handle: "Aa11Bb" }], problem: null });
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(2)); // for the vault as it is read now
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads);
  await offer();
  expect(details().getByRole("alert").textContent).toBe(`${lacks}${forValues}Activate a role…${azures}`);
  expect(panel().getByRole("status").textContent).toBe("");
  expect(go.Reveal).toHaveBeenCalledOnce();
});

// Something else can end while the dialog is open, and reads the vault again. The value that was refused is not
// asked for again, so the dialog stays with what Go finds for the vault then.
test("while the user only chooses a role for the values, a vault that is read again keeps the dialog, with the roles that Go finds then", async () => {
  go.Reveal.mockRejectedValue(trouble(Reason.NoRole));
  go.EligibleRoles.mockResolvedValue({ roles: [names, narrow, wide], problem: null });
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByTitle("1".repeat(32)));
  let end!: () => void;
  const real = go.MakeCurrent.getMockImplementation()!;
  go.MakeCurrent.mockImplementationOnce((...args) => new Promise((resolve) => (end = () => resolve(real(...args)))) as never);
  await user.click(await screen.findByRole("button", { name: "Make current" }));
  await show(user);
  await user.click(await offer());
  await user.type(reason(), "on call");
  let answer!: (found: Eligibility) => void;
  go.EligibleRoles.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  await act(async () => end());
  await waitFor(() => expect(go.EligibleRoles).toHaveBeenCalledTimes(2));
  // Go has forgotten what stood for the role before. Until it has answered, there is nothing to ask for.
  expect(said()).toBe("Looking for the roles again…");
  expect(send().getAttribute("aria-disabled")).toBe("true");
  await act(async () => answer({ roles: [names, { ...narrow, handle: "Aa11Bb" }], problem: null }));
  expect(send().getAttribute("aria-disabled")).toBe("false");
  expect([offers(), chosen(), reason().value]).toEqual([["Key Vault Secrets User"], ["Key Vault Secrets User"], "on call"]);
  await user.click(send());
  expect(go.ActivateRole.mock.calls).toEqual([["payments-prod", "Aa11Bb", 60, "on call"]]);
});

test("if Go finds no role that reads values when it looks again, the dialog says so, and the refusal offers none any more", async () => {
  const user = await closed();
  await user.click(await offer());
  go.ActivateRole.mockRejectedValueOnce(trouble(Reason.UnknownRole));
  go.EligibleRoles.mockResolvedValue({ roles: [names], problem: null });
  await user.click(send());
  await waitFor(() => expect(said()).toBe(noneForValues));
  expect(box().queryAllByRole("radio")).toEqual([]);
  expect(send().getAttribute("aria-disabled")).toBe("true");
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(details().getByRole("alert").textContent).toBe(lacks + azures);
});

test("the offer of the vault is for what the vault refuses, also after the dialog was open for the values", async () => {
  const user = await closed();
  await user.click(await offer());
  expect(offers()).toEqual(["Key Vault Secrets User", "Key Vault Administrator"]);
  await user.click(box().getByRole("button", { name: "Cancel" }));
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await user.keyboard("{F5}");
  await waitFor(() => expect(ways()).toEqual(["Activate a role…", "Give yourself access", "Try again"]));
  expect(offered()).toBe("You can activate a role that opens this vault for a time.");
  await user.click(await offer());
  expect(offers()).toEqual(["Key Vault Reader", "Key Vault Secrets User", "Key Vault Administrator"]);
  // It goes with its refusal, as it always has.
  await user.click(box().getByRole("button", { name: "Cancel" }));
  keeps({});
  await user.keyboard("{F5}");
  await waitFor(() => expect(rows()).toHaveLength(5));
  expect(screen.queryByRole("button", { name: "Activate a role…" })).toBeNull();
});

// A copy never shows its value to the window, and the bar with the clipboard says what has become of it. That bar
// is no part of a vault.
const bar = () => within(screen.getByRole("complementary", { name: "Clipboard" }));

/** uncopied opens a secret of a vault that lists everything and refuses the values for lack of a role, with these to activate, and asks for a copy. */
async function uncopied(roles: EligibleRole[] = [names, narrow, wide]) {
  go.Copy.mockRejectedValue(trouble(Reason.NoRole));
  go.EligibleRoles.mockResolvedValue({ roles, problem: null });
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  return user;
}

test("a copy that is refused for lack of a role offers a role that reads values where the bar says so", async () => {
  const user = await uncopied();
  await offer();
  const alert = bar().getByRole("alert");
  expect(alert.textContent).toBe(`${lacks}${forValues}Activate a role…${azures}`);
  expect(within(alert).getAllByRole("button").map((b) => [b.textContent, b.className])).toEqual([["Activate a role…", "primary"]]);
  expect(screen.getAllByRole("alert")).toEqual([alert]); // the details have nothing to say about a copy
  expect(go.EligibleRoles).toHaveBeenCalledExactlyOnceWith("payments-prod");
  // The list copies as well, and Go has said what there is for the vault as it was read.
  await user.click(screen.getByRole("button", { name: "Copy api-token" }));
  await offer();
  expect(go.Copy.mock.calls).toEqual([
    ["payments-prod", "db-password", "", ""],
    ["payments-prod", "api-token", "", ""],
  ]);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  // The dialog is the one of the vault, with the roles that read values and the narrowest of them chosen.
  await user.click(await offer());
  expect(box().getByRole("heading").textContent).toBe("Activate a role for payments-prod");
  expect(offers()).toEqual(["Key Vault Secrets User", "Key Vault Administrator"]);
  expect(chosen()).toEqual(["Key Vault Secrets User"]);
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  go.EligibleRoles.mockResolvedValue({ roles: [wide], problem: null });
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  // What Azure refused before says nothing about now, and nothing offers a role as if none were active.
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(screen.queryByRole("button", { name: "Activate a role…" })).toBeNull();
  expect(bar().getByRole("status").textContent).toBe("");
  expect(panel().getByRole("status").textContent).toBe(active + then);
  // Nothing is copied that the user has not asked for, however long anybody waits.
  for (let i = 0; i < 70; i++) await later(10_100);
  expect(go.Copy).toHaveBeenCalledTimes(2);
  expect(go.Reveal).not.toHaveBeenCalled();
  expect(bar().getByRole("status").textContent).toBe("");
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
});

test.each<[string, () => void]>([
  ["has none", () => go.EligibleRoles.mockResolvedValue({ roles: [], problem: null })],
  ["has none that reads values", () => go.EligibleRoles.mockResolvedValue({ roles: [names], problem: null })],
  ["has not answered", () => go.EligibleRoles.mockImplementation(() => new Promise(() => {}))],
  ["cannot be asked", () => go.EligibleRoles.mockRejectedValue(trouble(Reason.Unreachable))],
])("the refusal of a copy stays as it is where Azure %s", async (_, answer) => {
  go.Copy.mockRejectedValue(trouble(Reason.NoRole));
  answer();
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  const alert = await bar().findByRole("alert");
  await later(1000);
  expect(go.EligibleRoles).toHaveBeenCalledExactlyOnceWith("payments-prod");
  expect(alert.textContent).toBe(lacks + azures);
  expect(bar().getAllByRole("button").map((b) => b.textContent)).toEqual(["Dismiss"]);
  expect(screen.getAllByRole("alert")).toEqual([alert]);
  expect(panel().getByRole("status").textContent).toBe("");
});

test("Go is not asked for roles where a copy is refused for another reason, or from a vault that Azure does not list", async () => {
  const user = await open("payments-prod", "db-password");
  for (const problem of [trouble(Reason.NoPolicy), trouble(Reason.Disabled), trouble(Reason.Throttled)]) {
    go.Copy.mockRejectedValueOnce(problem);
    await user.click(screen.getByRole("button", { name: "Copy value" }));
    await bar().findByRole("alert");
    await later(1000);
  }
  expect(go.EligibleRoles).not.toHaveBeenCalled();
  contents["not-listed"] = [item(Kind.Secret, "db-password")];
  go.Copy.mockRejectedValue(trouble(Reason.NoRole));
  await user.type(screen.getByRole("searchbox", { name: "Find a vault" }), "not-listed{Enter}");
  const other = within(await screen.findByRole("tabpanel", { name: "not-listed" }));
  await user.click(await other.findByRole("button", { name: "Copy db-password" }));
  await waitFor(() => expect(bar().getByRole("alert").textContent).toBe(lacks + azures));
  await later(1000);
  expect(go.EligibleRoles).not.toHaveBeenCalled();
});

test("while a role that reads values is on its way, a copy that Azure still refuses says so, and Go is not asked for roles", async () => {
  const user = await uncopied();
  await user.click(await offer());
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  go.EligibleRoles.mockResolvedValue({ roles: [wide], problem: null });
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(60_000);
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(bar().getByRole("alert").textContent).toBe(notYet + azures));
  expect(bar().getAllByRole("button").map((b) => b.textContent)).toEqual(["Dismiss"]);
  // That is what this refusal says for as long as it is there, also when the ten minutes are over.
  for (let i = 0; i < 60; i++) await later(10_100);
  expect(bar().getByRole("alert").textContent).toBe(notYet + azures);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  expect(go.Copy).toHaveBeenCalledTimes(2);
  // A refusal after that is one as any other, with what there is to activate then.
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  await offer();
  expect(bar().getByRole("alert").textContent).toBe(`${lacks}${forValues}Activate a role…${azures}`);
  expect(go.EligibleRoles).toHaveBeenCalledTimes(2);
  // Once Azure lets the role work, a copy is one as any other.
  go.Copy.mockResolvedValue(30);
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(bar().getByRole("status").textContent).toBe("db-password from payments-prod is on the clipboard."));
  expect(screen.queryByRole("alert")).toBeNull();
});

// The role is the user's wherever they look, and so is the while that Azure takes to act on it.
test("the bar goes on saying that a new role takes a while when another vault is in view, and when the vault is closed", async () => {
  go.Copy.mockRejectedValue(trouble(Reason.NoRole));
  const user = await readsSoon();
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(bar().getByRole("alert").textContent).toBe(notYet + azures));
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  await screen.findByRole("button", { name: "Copy cookie-key" });
  await later(1000);
  expect(bar().getByRole("alert").textContent).toBe(notYet + azures);
  await user.click(screen.getByRole("tab", { name: "payments-prod" }));
  await later(1000);
  expect(bar().getByRole("alert").textContent).toBe(notYet + azures);
  await user.keyboard("{Control>}w{/Control}");
  expect(screen.queryByRole("tab", { name: "payments-prod" })).toBeNull();
  await later(1000);
  expect(bar().getByRole("alert").textContent).toBe(notYet + azures);
  await user.click(screen.getByRole("button", { name: "payments-prod" }));
  await screen.findByRole("button", { name: "Copy db-password" });
  await later(1000);
  expect(bar().getByRole("alert").textContent).toBe(notYet + azures);
  expect(bar().getAllByRole("button").map((b) => b.textContent)).toEqual(["Dismiss"]);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  expect(go.Copy).toHaveBeenCalledOnce();
});

// The roles that Go gives read the values too, and Azure takes as long to act on them as on a role that was
// activated. One that shows the names can work before one that reads the values.
test("after the user has given themselves access, a value that Azure still refuses says that a new role takes a while, and offers none", async () => {
  const user = await refused([wide]);
  await offer();
  await user.click(screen.getByRole("button", { name: "Give yourself access" }));
  keeps({});
  await later(10_100);
  go.Reveal.mockRejectedValue(trouble(Reason.NoRole));
  go.Copy.mockRejectedValue(trouble(Reason.NoRole));
  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  await show(user);
  await details().findByRole("alert");
  await later(1000);
  expect(details().getByRole("alert").textContent).toBe(notYet + azures);
  await user.click(details().getByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(bar().getByRole("alert").textContent).toBe(notYet + azures));
  await later(1000);
  expect(screen.queryByRole("button", { name: "Activate a role…" })).toBeNull();
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
  expect(go.GrantAccess).toHaveBeenCalledExactlyOnceWith("payments-prod");
});

// An address that is let through gives nobody a role.
test("after the user has let their address through, a value that is refused for lack of a role offers one as ever", async () => {
  keeps({ [Kind.Secret]: Reason.Firewall, [Kind.Key]: Reason.Firewall, [Kind.Certificate]: Reason.Firewall });
  go.EligibleRoles.mockResolvedValue({ roles: [narrow], problem: null });
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Let this address through" }));
  keeps({});
  await later(10_100);
  go.Reveal.mockRejectedValue(trouble(Reason.NoRole));
  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  await show(user);
  await offer();
  expect(details().getByRole("alert").textContent).toBe(`${lacks}${forValues}Activate a role…${azures}`);
  expect(go.AllowAddress).toHaveBeenCalledExactlyOnceWith("payments-prod");
});

test("access that the user has given themselves takes the refusal of a copy away that came before it", async () => {
  const user = await uncopied([narrow]);
  await offer();
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await user.keyboard("{F5}");
  await user.click(await screen.findByRole("button", { name: "Give yourself access" }));
  await waitFor(() => expect(bar().queryByRole("alert")).toBeNull());
  await later(1000);
  expect(bar().queryByRole("alert")).toBeNull();
  expect(go.Copy).toHaveBeenCalledOnce();
});

// The dialog of a vault says what has become of the role in that vault, so it is offered while that vault is in
// view. And what one vault has for its values is nothing that another one has.
test("the bar offers what the vault in view has for its own copy, and nothing for the copy of another vault", async () => {
  go.Copy.mockRejectedValue(trouble(Reason.NoRole));
  go.EligibleRoles.mockImplementation(async (name) => ({ roles: name === "web-prod" ? [narrow] : [], problem: null }));
  const user = await open("web-prod");
  await user.click(await screen.findByRole("button", { name: "Copy cookie-key" }));
  await offer();
  expect(bar().getByRole("alert").textContent).toBe(`${lacks}You can activate a role that reads the values of secrets in web-prod for a time.Activate a role…${azures}`);
  // With another vault in view, the bar goes on saying what was refused, without the offer.
  await user.click(screen.getByRole("button", { name: "payments-prod" }));
  await screen.findByRole("button", { name: "Copy db-password" });
  expect(bar().getByRole("alert").textContent).toBe(lacks + azures);
  expect(screen.queryByRole("button", { name: "Activate a role…" })).toBeNull();
  // Back in its vault the offer is back, and Go is not asked again for that.
  await user.click(screen.getByRole("tab", { name: "web-prod" }));
  await user.click(await offer());
  expect(box().getByRole("heading").textContent).toBe("Activate a role for web-prod");
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(go.EligibleRoles.mock.calls).toEqual([["web-prod"]]);
  // The other vault has no role for its values, so its refusal offers none.
  await user.click(screen.getByRole("tab", { name: "payments-prod" }));
  await user.click(screen.getByRole("button", { name: "Copy db-password" }));
  await waitFor(() => expect(go.EligibleRoles.mock.calls).toEqual([["web-prod"], ["payments-prod"]]));
  await later(1000);
  expect(bar().getByRole("alert").textContent).toBe(lacks + azures);
  // Nor does the first vault offer its role for a copy that is not its own.
  await user.click(screen.getByRole("tab", { name: "web-prod" }));
  await later(1000);
  expect(bar().getByRole("alert").textContent).toBe(lacks + azures);
  expect(screen.queryByRole("button", { name: "Activate a role…" })).toBeNull();
  expect(go.EligibleRoles).toHaveBeenCalledTimes(2);
});

test("a vault that is closed takes its offer away from the bar, and the refusal stays", async () => {
  const user = await uncopied();
  await offer();
  await user.keyboard("{Control>}w{/Control}");
  expect(screen.queryByRole("tab", { name: "payments-prod" })).toBeNull();
  expect(bar().getByRole("alert").textContent).toBe(lacks + azures);
  expect(screen.queryByRole("button", { name: "Activate a role…" })).toBeNull();
});

// The bar says of a copy what the details say of a value that is shown, and each says it of its own refusal.
test("a role that reads values and was activated for the vault takes the refusal of a copy away that came before it", async () => {
  const user = await uncopied([names, narrow]);
  await offer();
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await user.keyboard("{F5}");
  await waitFor(() => expect(ways()).toEqual(["Activate a role…", "Give yourself access", "Try again"]));
  await user.click(within(panel().getByRole("alert")).getByRole("button", { name: "Activate a role…" }));
  expect(offers()).toEqual(["Key Vault Reader", "Key Vault Secrets User"]);
  // The role that shows names says nothing about the values, and the bar goes on saying what it said.
  await user.click(pick("Key Vault Reader"));
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  go.EligibleRoles.mockResolvedValue({ roles: [{ ...narrow, handle: "Aa11Bb" }], problem: null });
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  expect(bar().getByRole("alert").textContent).toBe(`${lacks}${forValues}Activate a role…${azures}`);
  // The one that reads them does.
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  for (let i = 0; i < 61; i++) await later(10_100);
  await user.click(within(panel().getByRole("alert")).getByRole("button", { name: "Activate a role…" }));
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(bar().queryByRole("alert")).toBeNull();
  expect(go.Copy).toHaveBeenCalledOnce();
});

// The vault takes its offer back a moment after the bar has something else to say. The bar does not show it meanwhile.
test("what a vault has for a copy is never said of something else that goes wrong in the bar", async () => {
  go.EligibleRoles.mockResolvedValue({ roles: [narrow], problem: null });
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(bar().getByRole("status").textContent).toBe("db-password from payments-prod is on the clipboard."));
  go.Copy.mockRejectedValue(trouble(Reason.NoRole));
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  await offer();
  const said: string[] = [];
  const watch = new MutationObserver(() => said.push(bar().queryByRole("alert")?.textContent ?? ""));
  watch.observe(screen.getByRole("complementary", { name: "Clipboard" }), { subtree: true, childList: true, characterData: true });
  go.ClearClipboard.mockRejectedValueOnce(trouble(Reason.Other, { message: "another app is using the clipboard" }));
  await user.click(bar().getByRole("button", { name: "Clear now" }));
  await bar().findByText(/Another app is using the clipboard/);
  await later(1000);
  watch.disconnect();
  expect(said.some((text) => text.includes("Another app is using the clipboard"))).toBe(true);
  expect(said.filter((text) => text.includes("Activate a role…"))).toEqual([]);
  expect(screen.queryByRole("button", { name: "Activate a role…" })).toBeNull();
});

test("a role that reads values and was activated from the bar takes nothing else away that the details say of the value", async () => {
  go.Reveal.mockRejectedValue(trouble(Reason.Disabled));
  go.Copy.mockRejectedValue(trouble(Reason.NoRole));
  go.EligibleRoles.mockResolvedValue({ roles: [narrow], problem: null });
  const user = await open("payments-prod", "db-password");
  await show(user);
  const said = (await details().findByRole("alert")).textContent;
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  await user.click(await offer());
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await later(1000);
  expect(bar().queryByRole("alert")).toBeNull();
  expect(details().getByRole("alert").textContent).toBe(said);
});

test("a role that reads values takes nothing else away that the bar says", async () => {
  go.Copy.mockRejectedValue(trouble(Reason.Disabled));
  const user = await closed();
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  const said = (await bar().findByRole("alert")).textContent;
  await user.click(await offer());
  go.ActivateRole.mockResolvedValueOnce(became(Outcome.Active, active));
  await user.click(send());
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  await waitFor(() => expect(details().queryByRole("alert")).toBeNull());
  expect(bar().getByRole("alert").textContent).toBe(said);
  expect(go.EligibleRoles).toHaveBeenCalledOnce();
});
