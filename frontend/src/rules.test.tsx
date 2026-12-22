import { screen, waitFor, within } from "@testing-library/react";
import { expect, test } from "vitest";
import { go, nobody } from "./test/go";
import { open, start } from "./test/setup";

// Go keeps to the rules of an organization, and these settings are what counts under them. The page says why.
const none = { app: false, updates: "", clipboardSeconds: 0, noFiles: false, unclear: "" };
const settings = { theme: "system", clipboardSeconds: 30, pins: [], columns: ["expires", "updated"], appId: "", appTenant: "", updates: "tell", canInstall: true, fromStore: false, version: "2.0.0", demo: false, notice: "", folded: {}, paneWidths: {}, columnWidths: {}, rules: none };
const theirs = { appId: "abcdef01-2345-6789-abcd-ef0123456789", appTenant: "22222222-2222-2222-2222-222222222222" };

/** under opens the settings on a computer whose organization has set some rules. */
async function under(rules: Partial<typeof none>, more: Partial<typeof settings> = {}) {
  go.Settings.mockResolvedValue({ ...settings, ...more, rules: { ...none, ...rules } });
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Settings" }));
  const dialog = await screen.findByRole("dialog", { name: "Settings" });
  const value = (name: string) => within(dialog).getByText(name, { selector: "dt, dt *" }).closest("dt")!.nextElementSibling!;
  /** line is what the settings say next to a name. */
  const line = (name: string) => value(name).textContent;
  /** held is the line under that, if it is the one for what the organization has set. */
  const held = (name: string) => (value(name).nextElementSibling?.matches("dd.hint") ? value(name).nextElementSibling! : null);
  return { user, dialog, line, held, hint: (name: string) => held(name)?.textContent, select: (name: string) => within(dialog).getByRole<HTMLSelectElement>("combobox", { name }) };
}

const offered = (select: HTMLSelectElement) => [...select.options].map((o) => o.textContent);

test("without rules, the settings say nothing of an organization", async () => {
  const { dialog, select } = await under({});
  expect(dialog.textContent).not.toMatch(/organization/);
  expect(offered(select("Clear a copied secret after"))).toHaveLength(7);
  expect(select("New versions").disabled).toBe(false);
  expect(dialog.querySelector("dd.hint, [aria-describedby]")).toBeNull();
});

// As the dialog says under "New versions" how they are found. Beside a control there is no room for a sentence, and above it the
// sentence would not belong to it.
test("what the organization has set is said in one place for every setting: in a line of its own under it", async () => {
  const { line, held, hint, select } = await under({ app: true, updates: "tell", clipboardSeconds: 45, noFiles: true }, { ...theirs, clipboardSeconds: 45, canInstall: false });
  const all = ["Clear a copied secret after", "New versions", "Files with secrets", "App to sign in as"];
  expect(all.map(hint)).toEqual(["Your organization allows at most 45 seconds.", "Your organization does not let Strongroom install them.", "Set by your organization", "Set by your organization"]);
  expect(all.map(line).join()).not.toMatch(/organization/);
  // A screen reader hears it with the control that it is about.
  for (const name of all.slice(0, 2)) expect(document.getElementById(select(name).getAttribute("aria-describedby")!)).toBe(held(name));
});

// These tests lay nothing out. TestTheSettingsGiveRulesTheirLines in Go reads what the two classes tell the browser.
test("the ID of the organization's app has a line to itself", async () => {
  const { dialog, line, hint } = await under({ app: true }, theirs);
  expect(within(dialog).getByText(theirs.appId).closest("dd")!.className).toBe("whole");
  expect([line("App to sign in as"), hint("App to sign in as")]).toEqual([theirs.appId, "Set by your organization"]);
});

test("only times within the organization's can be chosen for a copied secret", async () => {
  const { user, hint, select } = await under({ clipboardSeconds: 60 }, { clipboardSeconds: 60 });
  const clear = select("Clear a copied secret after");
  expect(offered(clear)).toEqual(["10 seconds", "20 seconds", "30 seconds", "1 minute"]);
  expect(clear.selectedOptions[0].textContent).toBe("1 minute");
  expect(hint("Clear a copied secret after")).toBe("Your organization allows at most 1 minute.");
  await user.selectOptions(clear, "20 seconds");
  expect(go.SetClipboardSeconds).toHaveBeenCalledExactlyOnceWith(20);
});

test("a time of the organization's that the settings do not offer is the one that counts", async () => {
  const { hint, select } = await under({ clipboardSeconds: 45 }, { clipboardSeconds: 45 });
  expect(offered(select("Clear a copied secret after"))).toEqual(["10 seconds", "20 seconds", "30 seconds", "45 seconds"]);
  expect(select("Clear a copied secret after").selectedOptions[0].textContent).toBe("45 seconds");
  expect(hint("Clear a copied secret after")).toBe("Your organization allows at most 45 seconds.");
});

test("a rule of one second is said as one", async () => {
  const { hint, select } = await under({ clipboardSeconds: 1 }, { clipboardSeconds: 1 });
  expect(offered(select("Clear a copied secret after"))).toEqual(["1 second"]);
  expect(hint("Clear a copied secret after")).toBe("Your organization allows at most 1 second.");
});

// For a time that it did not understand, Go takes 10 seconds: the shortest that these settings offer. If they offer a shorter one, Go has to follow.
test("the strictest time is the shortest that the settings offer", async () => {
  const { select } = await under({ clipboardSeconds: 10 }, { clipboardSeconds: 10 });
  expect(offered(select("Clear a copied secret after"))).toEqual(["10 seconds"]);
});

test("updates that the organization has switched off stay off", async () => {
  const { hint, select } = await under({ updates: "off" }, { updates: "off", canInstall: false });
  expect(select("New versions").disabled).toBe(true);
  expect(select("New versions").selectedOptions[0].textContent).toBe("Never look for them");
  expect(hint("New versions")).toBe("Set by your organization");
});

test("where the organization lets Strongroom only tell, the user can still switch that off", async () => {
  const { user, hint, select } = await under({ updates: "tell" }, { updates: "tell", canInstall: false });
  expect(select("New versions").disabled).toBe(false);
  expect(offered(select("New versions"))).toEqual(["Tell me", "Never look for them"]);
  expect(hint("New versions")).toBe("Your organization does not let Strongroom install them.");
  await user.selectOptions(select("New versions"), "Never look for them");
  expect(go.SetUpdates).toHaveBeenCalledExactlyOnceWith("off");
});

test("the settings name what else the organization holds", async () => {
  const { line, hint } = await under({ app: true, noFiles: true }, theirs);
  expect([line("Files with secrets"), hint("Files with secrets")]).toEqual(["Not allowed", "Set by your organization"]);
  expect([line("App to sign in as"), hint("App to sign in as")]).toEqual([theirs.appId, "Set by your organization"]);
});

test("the settings say what Strongroom did not understand of the rules", async () => {
  const unclear = "Your organization has set AppID and Updates in a way that Strongroom does not understand, so the strictest counts there.";
  const { dialog, line, hint } = await under({ app: true, updates: "off", unclear }, { updates: "off", canInstall: false });
  expect(within(dialog).getByText(unclear)).toBeTruthy();
  expect([line("App to sign in as"), hint("App to sign in as")]).toEqual(["None that Strongroom can use", "Set by your organization"]);
});

test("the app that the organization has set cannot be changed", async () => {
  go.Start.mockResolvedValue(nobody);
  go.Settings.mockResolvedValue({ ...settings, ...theirs, rules: { ...none, app: true } });
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Use an app of your company" }));
  const dialog = within(await screen.findByRole("dialog", { name: "An app of your company" }));
  for (const [name, value] of [
    ["Application (client) ID", theirs.appId],
    ["Directory (tenant) ID", theirs.appTenant],
  ]) {
    const field = dialog.getByRole<HTMLInputElement>("textbox", { name });
    expect([field.disabled, field.value]).toEqual([true, value]);
    expect(field.getAttribute("aria-describedby") && document.getElementById(field.getAttribute("aria-describedby")!)!.textContent).toBe("Set by your organization");
  }
  expect(dialog.queryByRole("button", { name: "Save" })).toBeNull();
  expect(dialog.queryByRole("button", { name: "Stop using it" })).toBeNull();
  await user.click(dialog.getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.SetApp).not.toHaveBeenCalled();
});

test("an app of the organization's that cannot be used leaves nothing to type either", async () => {
  go.Start.mockResolvedValue(nobody);
  go.Settings.mockResolvedValue({ ...settings, rules: { ...none, app: true } });
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Use an app of your company" }));
  const dialog = within(await screen.findByRole("dialog", { name: "An app of your company" }));
  for (const name of ["Application (client) ID", "Directory (tenant) ID"]) {
    const field = dialog.getByRole<HTMLInputElement>("textbox", { name });
    expect([field.disabled, field.value]).toEqual([true, ""]);
    expect(document.getElementById(field.getAttribute("aria-describedby")!)!.textContent).toBe("Set by your organization");
  }
  expect(dialog.queryByRole("button", { name: "Save" })).toBeNull();
  expect(dialog.getByRole("button", { name: "Close" })).toBeTruthy();
});

const forbidden = "Your organization does not allow files with secrets.";
/** state is whether a button would do something, and what it says if not. */
const state = (button: HTMLElement) => [button.getAttribute("aria-disabled"), button.title];

test("where the organization forbids files with secrets, the list offers none", async () => {
  go.Settings.mockResolvedValue({ ...settings, rules: { ...none, noFiles: true } });
  const user = await open("payments-prod");
  const all = screen.getByRole("button", { name: "Save secrets to a file" });
  // Not only until the list is complete.
  await waitFor(() => expect(screen.getByRole("button", { name: "Copy secrets to another vault" }).getAttribute("aria-disabled")).toBe("false"));
  expect(state(all)).toEqual(["true", forbidden]);
  await user.click(all);

  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  await user.keyboard("{Control>}");
  await user.click(await screen.findByRole("row", { name: /^api-token\b/ }));
  await user.keyboard("{/Control}");
  const bar = within(screen.getByRole("group", { name: "Selected items" }));
  expect(state(bar.getByRole("button", { name: "Save to a file…" }))).toEqual(["true", forbidden]);
  expect(state(bar.getByRole("button", { name: "Copy to a vault…" }))).toEqual(["false", ""]);
  await user.click(bar.getByRole("button", { name: "Save to a file…" }));
  await user.pointer({ keys: "[MouseRight]", target: await screen.findByRole("row", { name: /^api-token\b/ }) });
  const entry = within(screen.getByRole("menu")).getByRole("menuitem", { name: "Save 2 secrets to a file…" });
  expect(state(entry)).toEqual(["true", forbidden]);
  await user.click(entry);
  expect(go.ExportSecrets).not.toHaveBeenCalled();
});

test("where the organization forbids files with secrets, a certificate is saved without its private key", async () => {
  go.Settings.mockResolvedValue({ ...settings, rules: { ...none, noFiles: true } });
  const user = await open("payments-prod", "pay");
  const withKey = await screen.findByRole("button", { name: "Save with private key" });
  expect(state(withKey)).toEqual(["true", forbidden]);
  await user.click(withKey);
  expect(go.ExportCertificate).not.toHaveBeenCalled();
  // Neither a certificate nor a public key is a secret.
  expect(state(screen.getByRole("button", { name: "Save certificate" }))).toEqual(["false", ""]);
  await user.click(screen.getByRole("button", { name: "Save certificate" }));
  expect(go.ExportCertificate).toHaveBeenCalledExactlyOnceWith("payments-prod", "pay", "", false);
  expect(await screen.findByText("pay.crt")).toBeTruthy();
});

test("without that rule, files with secrets are offered", async () => {
  const user = await open("payments-prod", "pay");
  expect(state(await screen.findByRole("button", { name: "Save with private key" }))).toEqual(["false", ""]);
  const all = screen.getByRole("button", { name: "Save secrets to a file" });
  await waitFor(() => expect(state(all)).toEqual(["false", "Save the secrets in the list to a file"]));
  await user.click(all);
  expect(go.ExportSecrets).toHaveBeenCalledOnce();
});

test("where the organization has switched updates off, nothing is offered or told about them", async () => {
  go.Update.mockResolvedValue({ version: "2.1.0", ready: false, tried: false, problem: null }); // which Go would not say there
  const { dialog } = await under({ updates: "off" }, { updates: "off", canInstall: false });
  expect(within(dialog).queryByRole("button", { name: "Look now" })).toBeNull();
  expect(document.body.textContent).not.toMatch(/GitHub|2\.1\.0/);
  expect(document.querySelector(".news")).toBeNull();
  expect(go.Update).not.toHaveBeenCalled();
});

test("where the organization lets Strongroom tell, it tells, and offers to look", async () => {
  go.Update.mockResolvedValue({ version: "2.1.0", ready: false, tried: false, problem: null });
  const { dialog } = await under({ updates: "tell" }, { updates: "tell", canInstall: false });
  expect(await within(dialog).findByText("Strongroom 2.1.0 is out.")).toBeTruthy();
  expect(within(dialog).getByRole("button", { name: "What is new" })).toBeTruthy();
  expect(within(dialog).queryByRole("button", { name: "Install" })).toBeNull();
});

test("the page for signing in says whom Strongroom talks to", async () => {
  go.Start.mockResolvedValue(nobody);
  const said = async () => (await screen.findByText(/Microsoft's own sign-in page/)).textContent;
  start();
  expect(await said()).toMatch(/Strongroom talks to Azure, and asks GitHub whether there is a newer version\.$/);
  document.body.innerHTML = "";
  go.Settings.mockResolvedValue({ ...settings, updates: "off", canInstall: false, rules: { ...none, updates: "off" } });
  start();
  expect(await said()).toMatch(/Strongroom talks to Azure\.$/);
});

// Somebody whom a rule keeps from signing in never gets to the settings, so the page for signing in has to say why.
test("the page for signing in says what Strongroom did not understand of the rules", async () => {
  go.Start.mockResolvedValue(nobody);
  const unclear = 'Your organization has set AppID in a way that Strongroom does not understand, so the strictest counts there. Strongroom does not know the name "<b>Update</b>" in your organization\'s rules, so it changes nothing.';
  go.Settings.mockResolvedValue({ ...settings, rules: { ...none, app: true, unclear } });
  start();
  // In the same words as the settings, and as text.
  expect((await screen.findByText(unclear)).closest(".welcome")).toBeTruthy();
  expect(document.querySelector("b")).toBeNull();
});

test("where the organization's app cannot be used, the page for signing in does not promise the browser", async () => {
  go.Start.mockResolvedValue(nobody);
  go.Settings.mockResolvedValue({ ...settings, rules: { ...none, app: true } });
  const user = start();
  // As Go says it to whoever tries.
  const said = await screen.findByText(/^Your organization's rules name an app that Strongroom cannot use, so only the session of the Azure CLI works here\. /);
  expect(said.textContent).toMatch(/ For that, run “az login” on this computer first\. Strongroom talks to Azure, and asks GitHub whether there is a newer version\.$/);
  expect(document.body.textContent).not.toMatch(/sign-in page|works as well/);
  // What cannot work is not what the page puts first: the Azure CLI is, and the browser is off and says why.
  const browser = screen.getByRole("button", { name: "Sign in with your browser" });
  expect(browser.getAttribute("aria-disabled")).toBe("true");
  expect(browser.title).toBe("Your organization's rules name an app that Strongroom cannot use.");
  expect(browser.className).not.toContain("primary");
  expect(screen.getByRole("button", { name: "Use the Azure CLI" }).className).toContain("primary");
  await user.click(browser);
  expect(go.SignIn).not.toHaveBeenCalled();
});

test("where the organization's app can be used, the page for signing in names it", async () => {
  go.Start.mockResolvedValue(nobody);
  go.Settings.mockResolvedValue({ ...settings, ...theirs, rules: { ...none, app: true } });
  start();
  expect((await screen.findByText(/Microsoft's own sign-in page/)).textContent).toContain(`The browser opens Microsoft's own sign-in page, for your company's app ${theirs.appId}. If you have run “az login”`);
  expect(document.body.textContent).not.toMatch(/cannot use/);
  expect(screen.getByRole("button", { name: "Sign in with your browser" }).className).toContain("primary");
  expect(screen.getByRole("button", { name: "Sign in with your browser" }).getAttribute("aria-disabled")).toBeNull();
  // An ID that breaks in the middle is hard to compare, so it stays in one piece.
  expect(screen.getByText(theirs.appId).className).toBe("whole");
});
