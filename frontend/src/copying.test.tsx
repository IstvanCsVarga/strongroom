import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, test } from "vitest";
import { Kind, Reason, type Copied } from "./api";
import { cancelled, contents, go, item, trouble } from "./test/go";
import { later, open } from "./test/setup";

const rows = () => screen.queryAllByRole("row").slice(1).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());
const all = () => screen.findByRole("button", { name: "Copy secrets to another vault" });
const ready = () => waitFor(async () => expect((await all()).getAttribute("aria-disabled")).toBe("false"));
const box = () => within(screen.getByRole("dialog"));
const to = () => box().getByRole<HTMLSelectElement>("combobox", { name: "To" });
const copy = () => box().getByRole("button", { name: "Copy" });
const nothing: Copied = { created: null, skipped: null, deleted: null, left: null, missing: null, rest: null, failed: "", vault: "", problem: null };

/** many opens the dialog for all that the list of payments-prod shows. */
async function many() {
  const user = await open("payments-prod");
  await ready();
  await user.click(await all());
  return user;
}

/** one opens the dialog for a single secret of payments-prod. */
async function one() {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy to a vault…" }));
  return user;
}

test("the secrets in the list go to another vault, and nothing else", async () => {
  contents["payments-prod"] = [item(Kind.Secret, "db-password"), item(Kind.Secret, "db-user"), item(Kind.Secret, "api-token"), item(Kind.Key, "db-key"), item(Kind.Secret, "db-lost", { managed: true })];
  const user = await many();
  expect(screen.getByRole("dialog", { name: "Copy 3 secrets from payments-prod" })).toBeTruthy();
  expect(box().getByText(/^The current version of each secret that the list shows goes to the vault that you choose/)).toBeTruthy();
  // Where they are is no place to copy them to.
  expect([...to().options].map((o) => o.text)).toEqual(["Choose a vault", "sandbox", "web-prod"]);
  expect(box().queryByRole("textbox")).toBeNull();
  let answer!: () => void;
  const real = go.CopySecrets.getMockImplementation()!;
  go.CopySecrets.mockImplementationOnce((...asked) => new Promise((resolve) => (answer = () => resolve(real(...asked)))) as never);
  await user.selectOptions(to(), "sandbox");
  expect(box().getByText("Development").parentElement!.textContent).toBe("Development / rg-sandbox / westeurope");
  await user.click(copy());
  await user.click(copy()); // once is enough
  expect(go.CopySecrets).toHaveBeenCalledExactlyOnceWith("payments-prod", ["api-token", "db-password", "db-user"], "sandbox", "");
  expect(box().getByRole("status").textContent).toBe("Copying…");
  expect(to().closest("fieldset")!.disabled).toBe(true);
  await act(async () => answer());
  expect(box().getByRole("status").textContent).toBe("3 secrets were copied to sandbox.");
  expect(document.activeElement).toBe(box().getByRole("button", { name: "Done" }));
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();

  // A search chooses some of them.
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "db");
  await waitFor(() => expect(screen.queryByRole("row", { name: /^api-token/ })).toBeNull());
  await user.click(await all());
  expect(screen.getByRole("dialog", { name: "Copy 2 secrets from payments-prod" })).toBeTruthy();
  await user.selectOptions(to(), "web-prod");
  await user.click(copy());
  expect(go.CopySecrets.mock.lastCall).toEqual(["payments-prod", ["db-password", "db-user"], "web-prod", ""]);
});

test("nothing is copied before there is a vault to copy to", async () => {
  const user = await many();
  await user.click(copy());
  expect(go.CopySecrets).not.toHaveBeenCalled();
  expect(to().validity.valid).toBe(false);
  expect(box().getByText("Only vaults that Azure lists for you in this tenant.")).toBeTruthy();
});

test("the other vault shows what has arrived", async () => {
  const user = await open("sandbox");
  await screen.findByText("This vault is empty");
  await user.click(screen.getByRole("button", { name: "payments-prod" }));
  await ready();
  await user.click(await all());
  await user.selectOptions(to(), "sandbox");
  await user.click(copy());
  await box().findByText("3 secrets were copied to sandbox.");
  await user.click(box().getByRole("button", { name: "Done" }));
  await user.click(screen.getByRole("tab", { name: "sandbox" }));
  await waitFor(() => expect(rows()).toEqual(["api-token", "db-password", "old-token"]));
});

test("one secret can get another name, and stay in its vault so", async () => {
  const user = await one();
  expect(screen.getByRole("dialog", { name: "Copy db-password" })).toBeTruthy();
  expect([...to().options].map((o) => o.text)).toEqual(["Choose a vault", "payments-prod", "sandbox", "web-prod"]);
  const name = box().getByRole<HTMLInputElement>("textbox", { name: "Name" });
  expect(name.value).toBe("db-password");
  // The same name in the same vault is the secret itself.
  await user.selectOptions(to(), "payments-prod");
  await user.click(copy());
  expect(name.validationMessage).toBe("A copy in the same vault needs another name.");
  await user.clear(name);
  await user.type(name, "DB-Password");
  await user.click(copy());
  await user.clear(name);
  await user.type(name, "db password");
  await user.click(copy());
  expect(go.CopySecrets).not.toHaveBeenCalled();
  await user.clear(name);
  await user.type(name, "db-password-2{Enter}");
  expect(go.CopySecrets).toHaveBeenCalledExactlyOnceWith("payments-prod", ["db-password"], "payments-prod", "db-password-2");
  await box().findByText("1 secret was copied to payments-prod.");
  await waitFor(() => expect(rows()).toContain("db-password-2"));

  // What was said is about the choice that it was said for.
  await user.selectOptions(to(), "sandbox");
  expect(box().getByRole("status").textContent).toBe("");
  // In another vault it can keep its name, and Go is not told one then.
  await user.clear(name);
  await user.type(name, "db-password");
  await user.click(copy());
  expect(go.CopySecrets.mock.lastCall).toEqual(["payments-prod", ["db-password"], "sandbox", ""]);
});

test("only the user's own secrets can be copied", async () => {
  const user = await open("payments-prod", "signing");
  await screen.findByDisplayValue(/BEGIN PUBLIC KEY/);
  expect(screen.queryByRole("button", { name: "Copy to a vault…" })).toBeNull();
  await user.click(screen.getByRole("row", { name: /^pay\b/ }));
  await screen.findByDisplayValue(/BEGIN CERTIFICATE/);
  expect(screen.queryByRole("button", { name: "Copy to a vault…" })).toBeNull();
});

test("people hear what was left out and why, and where a copy has stopped", async () => {
  const user = await many();
  await user.selectOptions(to(), "sandbox");
  go.CopySecrets.mockResolvedValueOnce({
    created: ["a"],
    skipped: ["b"],
    deleted: ["c", "d"],
    left: ["old-token"],
    missing: ["gone", "lost"],
    rest: ["f", "g"],
    failed: "e",
    vault: "sandbox",
    problem: trouble(Reason.Unsure).cause as never,
  });
  await user.click(copy());
  const said = (await box().findByText("1 secret was copied to sandbox before it stopped at e in sandbox.")).closest("[role=status]")!.textContent;
  expect(said).toMatch(/1 was there already and stays as it is: b\./);
  expect(said).toMatch(/2 were left out, because deleted secrets or certificates have their names: c, d\./);
  expect(said).toMatch(/1 was left out, because it is disabled or belongs to a certificate: old-token\./);
  expect(said).toMatch(/2 are not in payments-prod any more: gone, lost\./);
  expect(said).toMatch(/2 were not tried: f, g\./);
  expect(box().getByRole("alert").textContent).toMatch(/may have been created in sandbox\..*copy once more/);
  // From here they can go on.
  go.CopySecrets.mockResolvedValueOnce({ ...nothing, created: ["e", "f"], skipped: ["a", "b"], left: ["x", "y"], missing: ["z"] });
  await user.click(copy());
  const then = (await box().findByText("2 secrets were copied to sandbox.")).closest("[role=status]")!.textContent;
  expect(then).toMatch(/2 were there already and stay as they are: a, b\./);
  expect(then).toMatch(/2 were left out, because they are disabled or belong to certificates: x, y\./);
  expect(then).toMatch(/1 is not in payments-prod any more: z\./);
  expect(box().queryByRole("alert")).toBeNull();
});

test("nobody hears that nothing was copied if that is not certain", async () => {
  const user = await many();
  await user.selectOptions(to(), "sandbox");
  go.CopySecrets.mockResolvedValueOnce({ ...nothing, failed: "a", vault: "sandbox", rest: ["b"], problem: trouble(Reason.Unsure).cause as never });
  await user.click(copy());
  expect(await box().findByText("It stopped at a in sandbox.")).toBeTruthy();
  expect(box().queryByText(/No secrets were copied/)).toBeNull();
  expect(box().getByText("1 was not tried: b.")).toBeTruthy();
  // Without trouble it is certain.
  go.CopySecrets.mockResolvedValueOnce({ ...nothing, skipped: ["a", "b", "c"] });
  await user.click(copy());
  expect(await box().findByText("No secrets were copied to sandbox.")).toBeTruthy();
});

test("a copy that Azure or Strongroom refuses, and a no", async () => {
  const user = await many();
  await user.selectOptions(to(), "sandbox");
  go.CopySecrets.mockRejectedValueOnce(trouble(Reason.NoRole));
  await user.click(copy());
  expect((await box().findByRole("alert")).textContent).toMatch(/Key Vault Secrets User in the vault that the secrets come from, and Key Vault Secrets Officer in the one that they go to/);
  go.CopySecrets.mockRejectedValueOnce(trouble(Reason.NoPolicy));
  await user.click(copy());
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/permissions List and Get in the vault that the secrets come from, and List and Set in the one that they go to/));
  go.CopySecrets.mockRejectedValueOnce(trouble(Reason.Other, { message: "what is in payments-prod or in sandbox has changed meanwhile, so nothing was copied" }));
  await user.click(copy());
  await waitFor(() => expect(box().getByRole("alert").textContent).toContain("What is in payments-prod or in sandbox has changed meanwhile, so nothing was copied"));
  go.CopySecrets.mockResolvedValueOnce(null);
  await user.click(copy());
  await waitFor(() => expect(box().queryByRole("alert")).toBeNull());
  expect(box().getByRole("status").textContent).toBe("");
  expect(to().value).toBe("sandbox");
});

// What comes back without a word of Go's, such as a crash in Go, is no answer of Go's: nobody knows how far the copy has come.
test("a copy that ends without a word of Go's is one without a clear answer, and the vault that it went to shows what it has then", async () => {
  const user = await open("sandbox");
  await screen.findByText("This vault is empty");
  await user.click(screen.getByRole("button", { name: "payments-prod" }));
  await ready();
  await user.click(await all());
  await user.selectOptions(to(), "sandbox");
  go.CopySecrets.mockImplementationOnce(async () => {
    contents.sandbox = [item(Kind.Secret, "api-token")]; // one has arrived
    throw new Error("runtime error: index out of range");
  });
  await user.click(copy());
  expect((await box().findByRole("alert")).textContent).toMatch(/^It is not clear whether that worked\s*The secret may have been created in sandbox\./);
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await user.click(screen.getByRole("tab", { name: "sandbox" }));
  await waitFor(() => expect(rows()).toEqual(["api-token"]));
});

// The secret that may be there by now has the new name, and is in the vault that it came from.
test("an unclear answer about a copy under another name is about that name and its vault", async () => {
  const user = await one();
  await user.selectOptions(to(), "payments-prod");
  await user.type(box().getByRole("textbox", { name: "Name" }), "-2");
  go.CopySecrets.mockResolvedValueOnce({ ...nothing, failed: "db-password-2", vault: "payments-prod", problem: trouble(Reason.Unsure).cause as never });
  await user.click(copy());
  expect(await box().findByText("It stopped at db-password-2 in payments-prod.")).toBeTruthy();
  expect(box().getByRole("alert").textContent).toMatch(/may have been created in payments-prod\./);
});

test("people hear which of the two vaults is in the way", async () => {
  const user = await many();
  await user.selectOptions(to(), "sandbox");
  const says = async (vault: string, reason: Reason, said: string, alert: RegExp) => {
    go.CopySecrets.mockResolvedValueOnce({ ...nothing, vault, problem: trouble(reason).cause as never });
    await user.click(copy());
    expect(await box().findByText(said)).toBeTruthy();
    expect(box().getByRole("alert").textContent).toMatch(alert);
  };
  await says("sandbox", Reason.Firewall, "Nothing was copied, because sandbox did not say what it has.", /firewall keeps you out/);
  await says("payments-prod", Reason.Unreachable, "Nothing was copied, because payments-prod did not say what it has.", /No answer from payments-prod/);
  await says("sandbox", Reason.NoRole, "Nothing was copied, because sandbox did not say what it has.", /^You may not copy thissandbox uses Azure roles.*Secrets User in the vault that the secrets come from/);
  await says("sandbox", Reason.NoPolicy, "Nothing was copied, because sandbox did not say what it has.", /sandbox uses access policies.*List and Get in the vault that the secrets come from, and List and Set in the one/);
  // Whoever signs in to something else has no trouble with a vault.
  go.CopySecrets.mockResolvedValueOnce({ ...nothing, created: ["a"], rest: ["b", "c"], problem: trouble(Reason.Other, { message: "you have signed in to something else meanwhile" }).cause as never });
  await user.click(copy());
  expect(await box().findByText("1 secret was copied to sandbox before it stopped.")).toBeTruthy();
  expect(box().getByText("2 were not tried: b, c.")).toBeTruthy();
});

// Whoever closes the dialog would never hear what was created, and a change that is on its way would be cut off.
test("a copy that runs stays in sight, and ends when people stop it", async () => {
  const user = await one();
  await user.selectOptions(to(), "payments-prod");
  let answer!: (copied: Copied) => void;
  go.CopySecrets.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)) as never);
  go.Creating.mockResolvedValue({ done: 12, of: 300 });
  await user.type(box().getByRole("textbox", { name: "Name" }), "-2{Enter}");
  // The fields let go of the keyboard, so somebody else has to have it.
  expect(document.activeElement).toBe(copy());
  expect(box().getByRole("status").textContent).toBe("Copying…");
  expect(await box().findByText("12 of 300 so far.")).toBeTruthy();
  expect(box().queryByRole("button", { name: "Cancel" })).toBeNull();
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(false); // Escape
  dialog.close(); // what some browsers do at the second Escape
  fireEvent(dialog, new Event("close"));
  expect(screen.getByRole<HTMLDialogElement>("dialog").open).toBe(true);

  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Secret, "half-way")];
  await user.click(box().getByRole("button", { name: "Stop" }));
  await user.click(box().getByRole("button", { name: "Stop" })); // once is enough
  expect(go.StopCreating).toHaveBeenCalledTimes(1);
  expect(box().getByRole("status").textContent).toBe("Stopping after the secret that is on its way…");
  expect(cancelled).not.toContain("CopySecrets");
  await act(async () => answer({ ...nothing, created: ["a"], rest: ["b", "c"] }));
  const said = box().getByRole("status").textContent;
  expect(said).toMatch(/^1 secret was copied to payments-prod before you stopped it\./);
  expect(said).toMatch(/2 were not tried: b, c\.$/);
  expect(box().queryByText("12 of 300 so far.")).toBeNull();
  await waitFor(() => expect(rows()).toContain("half-way"));
  // Now there is nothing to lose.
  dialog.close();
  fireEvent(dialog, new Event("close"));
  expect(screen.queryByRole("dialog")).toBeNull();
});

// What Go has said of one copy is not about the next, which may still be reading the lists.
test("a copy starts without the progress of the one before", async () => {
  const user = await many();
  await user.selectOptions(to(), "sandbox");
  let answer!: (copied: Copied) => void;
  go.CopySecrets.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)) as never);
  go.Creating.mockResolvedValue({ done: 2, of: 3 });
  await user.click(copy());
  expect(await box().findByText("2 of 3 so far.")).toBeTruthy();
  await act(async () => answer({ ...nothing, created: ["a", "b"], rest: ["c"] }));
  expect(box().queryByText(/so far/)).toBeNull();
  go.CopySecrets.mockImplementationOnce(() => new Promise(() => {}));
  go.Creating.mockImplementationOnce(() => new Promise(() => {})); // Go has not said anything of this one yet
  go.Creating.mockResolvedValue({ done: 0, of: 0 });
  await user.click(copy());
  expect(box().getByRole("status").textContent).toBe("Copying…");
  expect(box().queryByText(/so far/)).toBeNull();
  // Nor is there a number before the first secret is on its way.
  await later(600);
  expect(go.Creating.mock.calls.length).toBeGreaterThan(2);
  expect(box().queryByText(/so far/)).toBeNull();
});

// A vault that Azure does not list opens when Go says yes to it, and that can be while a copy runs in another tab.
test("a copy that runs stays in sight when another vault opens meanwhile", async () => {
  go.Settings.mockResolvedValue({ ...(await go.Settings()), pins: ["build-agents"] });
  let allow!: (yes: boolean) => void;
  go.AllowVault.mockImplementationOnce(() => new Promise((resolve) => (allow = resolve)) as never);
  const user = await open("payments-prod");
  await ready();
  await user.click(screen.getByRole("button", { name: "build-agents" }));
  await user.click(await all());
  await user.selectOptions(to(), "sandbox");
  let answer!: (copied: Copied) => void;
  go.CopySecrets.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)) as never);
  await user.click(copy());
  await act(async () => allow(true));
  expect(screen.getByRole("tab", { name: "build-agents, not looked at yet" })).toBeTruthy();
  expect(box().getByRole("status").textContent).toBe("Copying…");
  expect(box().getByRole("button", { name: "Stop" })).toBeTruthy();
  expect(cancelled).not.toContain("CopySecrets");
  await act(async () => answer({ ...nothing, created: ["a", "b"] }));
  expect(box().getByRole("status").textContent).toBe("2 secrets were copied to sandbox.");
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

// Go answers with nothing if people stop it before it could ask them. Nothing is on its way then, and the window does not say that something is.
test("a copy that people stop before the question says that nothing was copied", async () => {
  const user = await many();
  await user.selectOptions(to(), "sandbox");
  let answer!: (copied: null) => void;
  go.CopySecrets.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)) as never);
  await user.click(copy());
  await user.click(box().getByRole("button", { name: "Stop" }));
  expect(box().getByRole("status").textContent).toBe("Stopping…");
  await act(async () => answer(null));
  expect(box().getByRole("status").textContent).toBe("No secrets were copied to sandbox before you stopped it.");
  expect(box().getByRole("button", { name: "Cancel" })).toBeTruthy();
  // What was said is about the choice that it was said for.
  await user.selectOptions(to(), "web-prod");
  expect(box().getByRole("status").textContent).toBe("");
  // The next one starts without a wish to stop, and whatever else ends it is said in its own words.
  await user.selectOptions(to(), "sandbox");
  let fail!: (e: Error) => void;
  go.CopySecrets.mockImplementationOnce(() => new Promise((_, reject) => (fail = reject)) as never);
  await user.click(copy());
  expect(box().getByRole("status").textContent).toBe("Copying…");
  await user.click(box().getByRole("button", { name: "Stop" }));
  await act(async () => fail(trouble(Reason.NoRole)));
  expect(box().getByRole("alert").textContent).toMatch(/You may not copy this/);
  expect(box().getByRole("status").textContent).toBe("");
});

test("before a copy runs, the dialog closes as any other", async () => {
  const user = await many();
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(true);
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.StopCreating).not.toHaveBeenCalled();
  expect(go.Creating).not.toHaveBeenCalled();
});

// A copy of only some of the secrets would look like one of all of them.
test("nothing is copied from a list that is not complete", async () => {
  const items = go.Items.getMockImplementation()!;
  let rest!: () => void;
  go.Items.mockImplementation(async (vault, kind, next) => {
    if (kind !== Kind.Secret) return items(vault, kind, next);
    if (!next) return { items: [item(Kind.Secret, "a")], next: "2" };
    await new Promise<void>((resolve) => (rest = resolve));
    throw trouble(Reason.Throttled);
  });
  const user = await open("payments-prod");
  await screen.findByRole("row", { name: /^a / });
  await user.click(await all());
  expect(screen.queryByRole("dialog")).toBeNull();
  await act(async () => rest());
  await screen.findByText(/incomplete/);
  await user.click(await all());
  expect(screen.queryByRole("dialog")).toBeNull();
});

// What the user types would end up in the system's word lists and forms.
test("the field for the name keeps and checks nothing", async () => {
  await one();
  const field = box().getByRole("textbox", { name: "Name" });
  expect(["autocomplete", "autocorrect", "autocapitalize", "spellcheck"].map((a) => field.getAttribute(a))).toEqual(["off", "off", "off", "false"]);
});
