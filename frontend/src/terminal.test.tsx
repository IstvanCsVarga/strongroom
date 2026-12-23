import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent, { type UserEvent } from "@testing-library/user-event";
import { createElement } from "react";
import { expect, test, vi } from "vitest";
import { Reason } from "./api";
import { go, trouble } from "./test/go";
import { open, start } from "./test/setup";

const settings = { theme: "system", clipboardSeconds: 30, pins: [] as string[], columns: ["expires", "updated"], appId: "", appTenant: "", updates: "tell", canInstall: true, fromStore: false, version: "2.0.0", demo: false, notice: "", folded: {}, paneWidths: {}, columnWidths: {}, rules: { app: false, updates: "", clipboardSeconds: 0, noFiles: false, unclear: "" } };
const all = "It has KEY_VAULT_NAME, AZURE_SUBSCRIPTION_ID and AZURE_TENANT_ID set.";
const button = () => screen.getByRole("button", { name: "Open a terminal for this vault" });
/** said is what the open vault says has come of it, as a screen reader hears it. */
const said = (vault: string) => [...within(screen.getByRole("tabpanel", { name: vault })).getByRole("status").querySelectorAll("p")].map((p) => p.textContent);
/** press is Ctrl and T. */
const press = (more = {}, on: Element = document.body) => fireEvent.keyDown(on, { key: "t", code: "KeyT", ctrlKey: true, ...more });
const rightClick = (user: UserEvent, target: Element) => user.pointer({ keys: "[MouseRight]", target });
const vault = (name: string) => within(screen.getByRole("navigation", { name: "Vaults" })).getByRole("button", { name });
const entries = () => within(screen.getByRole("menu")).getAllByRole("menuitem").map((e) => e.textContent);
const entry = (name: string) => within(screen.getByRole("menu")).getByRole("menuitem", { name });
const tabs = () => screen.queryAllByRole("tab").map((t) => `${t.textContent}${t.getAttribute("aria-selected") === "true" ? " (open)" : ""}`);

// The page names the vault and nothing else. Go says which names the terminal has.
test("an open vault has a button that opens a terminal for it", async () => {
  const user = await open("payments-prod");
  expect(button().title).toBe("Open a terminal for this vault (Ctrl+T)");
  expect(button().textContent).toBe("");
  expect(screen.getByRole("button", { name: "Open in the Azure portal" }).nextElementSibling).toBe(button());
  await user.click(button());
  expect(go.OpenTerminal.mock.calls).toEqual([["payments-prod"]]);
  await waitFor(() => expect(said("payments-prod")).toEqual([`A terminal opens for payments-prod. ${all}`]));
  // The line goes when the user turns to something else, as the others do.
  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  expect(said("payments-prod")).toEqual([]);
});

// Azure does not say where a vault is that it does not list, and Go makes nothing up.
test("the line names only what Go has set", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await user.type(screen.getByRole("searchbox", { name: "Find a vault" }), "Build-Agents");
  await user.click(await screen.findByRole("button", { name: "Open Build-Agents by name" }));
  await screen.findByRole("tabpanel", { name: "build-agents" });
  expect(screen.queryByRole("button", { name: "Open in the Azure portal" })).toBeNull();
  go.OpenTerminal.mockResolvedValue(["KEY_VAULT_NAME", "AZURE_TENANT_ID"]);
  await user.click(button());
  expect(go.OpenTerminal.mock.calls).toEqual([["build-agents"]]);
  await waitFor(() => expect(said("build-agents")).toEqual(["A terminal opens for build-agents. It has KEY_VAULT_NAME and AZURE_TENANT_ID set."]));
});

// The vaults of the demo are made up, so Go opens nothing there. It still says which names a terminal would have.
test("the demo says that it opens no terminal", async () => {
  go.Settings.mockResolvedValue({ ...settings, demo: true });
  const user = await open("payments-prod");
  await user.click(button());
  expect(go.OpenTerminal.mock.calls).toEqual([["payments-prod"]]);
  await waitFor(() => expect(said("payments-prod")).toEqual(["The demo opens no terminal. One would have KEY_VAULT_NAME, AZURE_SUBSCRIPTION_ID and AZURE_TENANT_ID set."]));
});

test("a terminal that does not open says why, as the portal does", async () => {
  const user = await open("payments-prod");
  go.OpenTerminal.mockRejectedValue(trouble(Reason.Other, { message: "there is no terminal that Strongroom knows" }));
  await user.click(button());
  expect(await screen.findByText("There is no terminal that Strongroom knows")).toBeTruthy();
  expect(said("payments-prod")).toEqual([]);
  // What it said before is not true any more.
  go.OpenTerminal.mockResolvedValueOnce(["KEY_VAULT_NAME", "AZURE_TENANT_ID"]);
  await user.click(button());
  await waitFor(() => expect(said("payments-prod")).toHaveLength(1));
  await user.click(button());
  await waitFor(() => expect(said("payments-prod")).toEqual([]));
});

// Go waits for Azure's list of vaults where it has none with the vault, and that can take minutes. A press is not
// held back, so several calls can be on their way at once.
test("the buttons for a terminal and for the portal are marked while a call of their own is on its way, until the last of them has ended", async () => {
  const user = await open("payments-prod");
  const portal = () => screen.getByRole("button", { name: "Open in the Azure portal" });
  const marked = () => [button(), portal()].map((b) => b.getAttribute("aria-busy") === "true");
  const answers: [(names: string[]) => void, (e: Error) => void][] = [];
  go.OpenTerminal.mockImplementation(() => new Promise((yes, no) => answers.push([yes, no])));
  expect(marked()).toEqual([false, false]);
  press(); // the key goes the same way as the button
  expect(marked()).toEqual([true, false]);
  await user.click(button());
  expect(go.OpenTerminal).toHaveBeenCalledTimes(2);
  await act(async () => answers[0][0](["KEY_VAULT_NAME"]));
  expect(marked()).toEqual([true, false]); // the other one is still on its way
  await act(async () => answers[1][1](trouble(Reason.Other, { message: "Azure's list of your vaults did not come" })));
  expect(marked()).toEqual([false, false]);
  let opened!: () => void;
  go.OpenPortal.mockImplementation(() => new Promise<void>((yes) => (opened = yes)));
  await user.click(portal());
  expect(marked()).toEqual([false, true]);
  await act(async () => opened());
  expect(marked()).toEqual([false, false]);
});

test("Ctrl and T open a terminal for the vault in front", async () => {
  const user = await open("payments-prod");
  await user.click(vault("web-prod"));
  await screen.findByRole("tabpanel", { name: "web-prod" });
  expect(tabs()).toEqual(["payments-prod", "web-prod (open)"]);
  expect(press()).toBe(false); // the key is taken: the web view does nothing else with it
  expect(go.OpenTerminal.mock.calls).toEqual([["web-prod"]]);
  await waitFor(() => expect(said("web-prod")).toEqual([`A terminal opens for web-prod. ${all}`]));
  // As for the other shortcuts, it is the key that has the T on a keyboard with Latin letters.
  press({ key: "T" }); // with Caps Lock
  press({ key: "е" }); // a Russian keyboard
  expect(go.OpenTerminal.mock.calls).toEqual([["web-prod"], ["web-prod"], ["web-prod"]]);
  // Other keys are other shortcuts, or none. The key left of the 1 types a 0 on a Hungarian keyboard, and Ctrl+0 is the size of the page.
  const others = [{ ctrlKey: false }, { shiftKey: true }, { altKey: true }, { ctrlKey: false, metaKey: true }, { key: "y", code: "KeyY" }, { key: "`", code: "Backquote" }, { key: "0", code: "Backquote" }];
  for (const other of others) expect(press(other), JSON.stringify(other)).toBe(true);
  expect(go.OpenTerminal).toHaveBeenCalledTimes(3);
});

// A key that is held down comes again and again. One press is one terminal.
test("a held key asks for one terminal", async () => {
  await open("payments-prod");
  expect(press()).toBe(false);
  for (let i = 0; i < 5; i++) expect(press({ repeat: true })).toBe(false); // the key is still taken
  expect(go.OpenTerminal).toHaveBeenCalledTimes(1);
  press();
  expect(go.OpenTerminal).toHaveBeenCalledTimes(2);
});

test("the shortcut waits behind a dialog, and works from a text field as the others do", async () => {
  const user = await open("payments-prod");
  await user.keyboard("{Control>},{/Control}");
  await user.click(await screen.findByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  const search = screen.getByRole("searchbox", { name: "Find in payments-prod" });
  search.focus();
  press({}, search);
  expect(go.OpenTerminal.mock.calls).toEqual([["payments-prod"]]);
  await user.keyboard("{Control>},{/Control}");
  const box = await screen.findByRole("dialog", { name: "Settings" });
  press();
  press({}, box);
  expect(go.OpenTerminal).toHaveBeenCalledTimes(1);
});

test("on a Mac it is ⌘ and T", async () => {
  vi.stubGlobal("navigator", { userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko)" });
  vi.resetModules(); // the page asks once which system it is on, when it loads
  const { default: App } = await import("./App");
  vi.unstubAllGlobals();
  render(createElement(App));
  const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
  await user.click(await screen.findByRole("button", { name: "payments-prod" }));
  expect(button().title).toBe("Open a terminal for this vault (⌘T)");
  expect(press()).toBe(true); // Ctrl and T swap two letters in a text field there
  expect(go.OpenTerminal).not.toHaveBeenCalled();
  expect(press({ ctrlKey: false, metaKey: true })).toBe(false);
  expect(go.OpenTerminal.mock.calls).toEqual([["payments-prod"]]);
  await rightClick(user, vault("payments-prod"));
  expect(within(entry("Open a terminal")).getByText("⌘T")).toBeTruthy();
  expect(entry("Open a terminal").getAttribute("aria-keyshortcuts")).toBe("Meta+T");
});

test("the menu of a vault opens a terminal for it, and does not open the vault", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await rightClick(user, vault("web-prod"));
  expect(entries().slice(4, 7)).toEqual(["Compare with another vault…", "Open in the Azure portal", "Open a terminal"]);
  expect(entry("Open a terminal").getAttribute("aria-keyshortcuts")).toBeNull();
  await user.click(entry("Open a terminal"));
  expect(screen.queryByRole("menu")).toBeNull();
  expect(go.OpenTerminal.mock.calls).toEqual([["web-prod"]]);
  expect(tabs()).toEqual([]);
  expect(go.Items).not.toHaveBeenCalled();
  go.OpenTerminal.mockRejectedValue(trouble(Reason.Other, { message: "a terminal was opened less than a second ago" }));
  await rightClick(user, vault("web-prod"));
  await user.click(entry("Open a terminal"));
  expect(await screen.findByText("A terminal was opened less than a second ago")).toBeTruthy();
});

// The list of vaults has no line that could say what the demo does in place of a terminal, as an open vault has.
test("in the demo, the menu of a vault says that it opens no terminal, and asks Go for none", async () => {
  go.Settings.mockResolvedValue({ ...settings, demo: true });
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await rightClick(user, vault("web-prod"));
  expect(entry("Open a terminal").getAttribute("aria-disabled")).toBe("true");
  expect(entry("Open a terminal").title).toBe("The demo opens no terminal.");
  await user.click(entry("Open a terminal"));
  expect(go.OpenTerminal).not.toHaveBeenCalled();
});

// The shortcut is for the vault in front, so only its menu names it.
test("the menu names the shortcut for the vault in front", async () => {
  const user = await open("payments-prod");
  await rightClick(user, vault("payments-prod"));
  expect(entry("Open a terminal").getAttribute("aria-keyshortcuts")).toBe("Control+T");
  expect(within(entry("Open a terminal")).getByText("Ctrl+T")).toBeTruthy();
  await user.keyboard("{Escape}");
  await rightClick(user, vault("web-prod"));
  expect(entry("Open a terminal").getAttribute("aria-keyshortcuts")).toBeNull();
});

// A pin is kept for all tenants, and the page can pin any name. Go opens a terminal
// for a vault that Azure lists here, or that the user has opened.
test("a pinned vault that Azure does not list gets a terminal once it is open", async () => {
  go.Settings.mockResolvedValue({ ...settings, pins: ["Build-Agents"] });
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await rightClick(user, vault("Build-Agents"));
  expect(entries().slice(4)).toEqual(["Compare with another vault…", "Open a terminal", "Look inside all vaults"]);
  expect([entry("Open a terminal").getAttribute("aria-disabled"), entry("Open a terminal").title]).toEqual(["true", "Azure has not listed this vault for you in this tenant. Open it first."]);
  await user.click(entry("Open a terminal"));
  expect(go.OpenTerminal).not.toHaveBeenCalled();
  await user.click(entry("Open"));
  await waitFor(() => expect(tabs()).toEqual(["build-agents (open)"]));
  await rightClick(user, vault("Build-Agents"));
  expect([entry("Open a terminal").getAttribute("aria-disabled"), entry("Open a terminal").title]).toEqual([null, ""]);
  await user.click(entry("Open a terminal"));
  expect(go.OpenTerminal.mock.calls).toEqual([["Build-Agents"]]);
});
