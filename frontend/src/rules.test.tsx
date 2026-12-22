import { screen, within } from "@testing-library/react";
import { expect, test } from "vitest";
import { go, nobody } from "./test/go";
import { start } from "./test/setup";

// Go keeps to the rules of an organization, and these settings are what counts under them. The page says why.
const none = { app: false, updates: "", clipboardSeconds: 0, noFiles: false, unclear: "" };
const settings = { theme: "system", clipboardSeconds: 30, pins: [], columns: ["expires", "updated"], appId: "", appTenant: "", updates: "tell", canInstall: true, fromStore: false, version: "2.0.0", demo: false, notice: "", folded: {}, rules: none };
const theirs = { appId: "abcdef01-2345-6789-abcd-ef0123456789", appTenant: "22222222-2222-2222-2222-222222222222" };

/** under opens the settings on a computer whose organization has set some rules. */
async function under(rules: Partial<typeof none>, more: Partial<typeof settings> = {}) {
  go.Settings.mockResolvedValue({ ...settings, ...more, rules: { ...none, ...rules } });
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Settings" }));
  const dialog = await screen.findByRole("dialog", { name: "Settings" });
  /** line is what the settings say next to a name. */
  const line = (name: string) => within(dialog).getByText(name, { selector: "dt, dt *" }).closest("dt")!.nextElementSibling!.textContent;
  return { user, dialog, line, select: (name: string) => within(dialog).getByRole<HTMLSelectElement>("combobox", { name }) };
}

const offered = (select: HTMLSelectElement) => [...select.options].map((o) => o.textContent);

test("without rules, the settings say nothing of an organization", async () => {
  const { dialog, select } = await under({});
  expect(dialog.textContent).not.toMatch(/organization/);
  expect(offered(select("Clear a copied secret after"))).toHaveLength(7);
  expect(select("New versions").disabled).toBe(false);
});

test("only times within the organization's can be chosen for a copied secret", async () => {
  const { user, line, select } = await under({ clipboardSeconds: 60 }, { clipboardSeconds: 60 });
  const clear = select("Clear a copied secret after");
  expect(offered(clear)).toEqual(["10 seconds", "20 seconds", "30 seconds", "1 minute"]);
  expect(clear.selectedOptions[0].textContent).toBe("1 minute");
  expect(line("Clear a copied secret after")).toContain("Your organization allows at most 1 minute.");
  await user.selectOptions(clear, "20 seconds");
  expect(go.SetClipboardSeconds).toHaveBeenCalledExactlyOnceWith(20);
});

test("a time of the organization's that the settings do not offer is the one that counts", async () => {
  const { line, select } = await under({ clipboardSeconds: 45 }, { clipboardSeconds: 45 });
  expect(offered(select("Clear a copied secret after"))).toEqual(["10 seconds", "20 seconds", "30 seconds", "45 seconds"]);
  expect(select("Clear a copied secret after").selectedOptions[0].textContent).toBe("45 seconds");
  expect(line("Clear a copied secret after")).toContain("Your organization allows at most 45 seconds.");
});

test("updates that the organization has switched off stay off", async () => {
  const { line, select } = await under({ updates: "off" }, { updates: "off", canInstall: false });
  expect(select("New versions").disabled).toBe(true);
  expect(select("New versions").selectedOptions[0].textContent).toBe("Never look for them");
  expect(line("New versions")).toContain("Set by your organization");
});

test("where the organization lets Strongroom only tell, the user can still switch that off", async () => {
  const { user, line, select } = await under({ updates: "tell" }, { updates: "tell", canInstall: false });
  expect(select("New versions").disabled).toBe(false);
  expect(offered(select("New versions"))).toEqual(["Tell me", "Never look for them"]);
  expect(line("New versions")).toContain("Your organization does not let Strongroom install them.");
  await user.selectOptions(select("New versions"), "Never look for them");
  expect(go.SetUpdates).toHaveBeenCalledExactlyOnceWith("off");
});

test("the settings name what else the organization holds", async () => {
  const { line } = await under({ app: true, noFiles: true }, theirs);
  expect(line("Files with secrets")).toBe("Set by your organizationNot allowed");
  expect(line("App to sign in as")).toBe(`Set by your organization${theirs.appId}`);
});

test("the settings say what Strongroom did not understand of the rules", async () => {
  const unclear = "Your organization has set AppID and Updates in a way that Strongroom does not understand, so the strictest counts there.";
  const { dialog, line } = await under({ app: true, updates: "off", unclear }, { updates: "off", canInstall: false });
  expect(within(dialog).getByText(unclear)).toBeTruthy();
  expect(line("App to sign in as")).toBe("Set by your organizationNone that Strongroom can use");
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
