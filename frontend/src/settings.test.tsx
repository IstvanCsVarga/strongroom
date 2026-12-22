import { act, screen, waitFor, within } from "@testing-library/react";
import { expect, test } from "vitest";
import { Reason, type Problem } from "./api";
import { ada, fabrikam, go, next, trouble } from "./test/go";
import { later, open, start } from "./test/setup";

const settings = { theme: "system", clipboardSeconds: 30, pins: [], columns: ["expires", "updated"], appId: "", appTenant: "", updates: "tell", canInstall: true, fromStore: false, version: "2.0.0", demo: false, notice: "", folded: {}, paneWidths: {}, columnWidths: {}, rules: { app: false, updates: "", clipboardSeconds: 0, noFiles: false, unclear: "" } };
const theme = () => document.documentElement.dataset.theme;

test("the theme follows the system or the setting", async () => {
  const user = start();
  await waitFor(() => expect(theme()).toBe("light"));
  await user.click(await screen.findByRole("button", { name: "Settings" }));
  go.Settings.mockResolvedValue({ ...settings, theme: "dark" });
  await user.click(screen.getByRole("radio", { name: "Dark" }));
  expect(go.SetTheme).toHaveBeenCalledExactlyOnceWith("dark");
  await waitFor(() => expect(theme()).toBe("dark"));
});

// Somebody who wants it dark does not want it bright for a moment first.
test("until the user's theme is known, the window's own colour shows", async () => {
  delete document.documentElement.dataset.theme;
  let answer!: () => void;
  go.Settings.mockImplementation(() => new Promise((resolve) => (answer = () => resolve({ ...settings, theme: "dark" }))));
  start();
  await later(100);
  expect(theme()).toBeUndefined();
  await act(async () => answer());
  expect(theme()).toBe("dark");
});

test("an open dialog keeps shortcuts from what is behind it", async () => {
  const user = await open("payments-prod");
  await user.click(screen.getByRole("button", { name: "Settings" }));
  await user.keyboard("{Control>}w{/Control}");
  expect(document.querySelectorAll(".tab")).toHaveLength(1);
  await user.click(screen.getByRole("button", { name: "Done" }));
  await user.keyboard("{Control>}w{/Control}");
  expect(document.querySelectorAll(".tab")).toHaveLength(0);
});

test("how long a secret stays on the clipboard", async () => {
  go.Settings.mockResolvedValue({ ...settings, clipboardSeconds: 45 }); // by hand, in the file
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Settings" }));
  const select = await screen.findByRole<HTMLSelectElement>("combobox", { name: "Clear a copied secret after" });
  expect(select.selectedOptions[0].textContent).toBe("45 seconds");
  await user.selectOptions(select, "Never");
  expect(go.SetClipboardSeconds).toHaveBeenCalledExactlyOnceWith(0);
});

test("a setting that cannot be saved says so", async () => {
  go.SetTheme.mockRejectedValue(trouble(Reason.Other, { message: "the disk is full" }));
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Settings" }));
  const dialog = await screen.findByRole("dialog", { name: "Settings" });
  await user.click(within(dialog).getByRole("radio", { name: "Dark" }));
  expect(await within(dialog).findByText("The disk is full")).toBeTruthy();
});

test("the settings say who is signed in, and how", async () => {
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Settings" }));
  const dialog = await screen.findByRole("dialog", { name: "Settings" });
  expect(dialog.textContent).toMatch(/ada@contoso\.com.*Azure CLI/);
  expect(dialog.textContent).toMatch(/2\.0\.0/);
});

test("notices and the demo are pointed out", async () => {
  go.Settings.mockResolvedValue({ ...settings, demo: true, notice: "your settings were damaged" });
  const user = start();
  expect(await screen.findByText("Your settings were damaged")).toBeTruthy();
  expect(screen.getByText("Demo")).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Dismiss" }));
  expect(screen.queryByText("Your settings were damaged")).toBeNull();
  await user.click(await screen.findByRole("button", { name: "Pin sandbox" })); // which reads the settings again
  await later(100);
  expect(screen.queryByText("Your settings were damaged")).toBeNull();
});

test("a start that fails says so", async () => {
  go.Start.mockRejectedValue(trouble(Reason.Other, { message: "something broke" }));
  start();
  expect(await screen.findByText("Something broke")).toBeTruthy();
});

test("a session with a problem works, and the problem is shown", async () => {
  go.Start.mockResolvedValue({ ...ada, problem: trouble(Reason.Other, { message: "the settings could not be saved" }).cause as Problem });
  start();
  expect(await screen.findByText("The settings could not be saved")).toBeTruthy();
  expect(await screen.findByRole("button", { name: "payments-prod" })).toBeTruthy();
});

test("every reason gets its own explanation and a way out", async () => {
  const buttons = (alert: HTMLElement) => within(alert).queryAllByRole("button").map((b) => b.textContent);
  const seen = new Set<string>();
  for (const [reason, more, text, ways] of [
    [Reason.NoRole, {}, /ask someone .* for the role .* ten minutes/i, ["Give yourself access", "Try again"]],
    [Reason.NoPolicy, {}, /access policies/, ["Give yourself an access policy…", "Try again"]],
    [Reason.Firewall, { address: "203.0.113.7", public: true }, /203\.0\.113\.7/, ["Let this address through", "Try again"]],
    [Reason.Firewall, {}, /the address you connect from/, ["Try again"]],
    [Reason.PrivateOnly, {}, /network or VPN/, ["Try again"]],
    [Reason.WrongTenant, { tenant: fabrikam, signIn: "x" }, /Fabrikam/, ["Sign in there", "Try again"]],
    [Reason.WrongTenant, {}, /another tenant/, ["Try again"]],
    [Reason.Unreachable, {}, /No answer from payments-prod/, ["Try again"]],
    [Reason.Intercepted, {}, /proxy/, ["Try again"]],
    [Reason.NotFound, {}, /not there any more/, ["Try again"]],
    [Reason.Throttled, {}, /slow down/, ["Try again"]],
    [Reason.SignIn, { signIn: "x" }, /wants you to sign in/, ["Sign in", "Try again"]],
    [Reason.NoCLI, {}, /not installed/, ["Sign in with your browser", "Try again"]],
    [Reason.OtherUser, {}, /another account/, ["Continue with that account", "Try again"]],
    [Reason.Other, { message: "something new" }, /Something new/, ["Try again"]],
    ["invented-later" as Reason, { message: "something new" }, /Something new/, ["Try again"]],
  ] as const) {
    go.Items.mockRejectedValue(trouble(reason, more));
    await open("payments-prod");
    const alert = await screen.findByRole("alert");
    expect(alert.textContent, reason).toMatch(text);
    expect(buttons(alert), reason).toEqual(ways);
    seen.add(alert.querySelector("strong")!.textContent!);
    document.body.innerHTML = "";
  }
  expect(seen.size).toBe(13);
});

// A crash in Go, or a call that the guard refuses, carries no explanation.
test("errors of an unknown kind are shown as well", async () => {
  for (const e of [new Error("the window may not call this"), "just text", undefined]) {
    go.Items.mockRejectedValue(e);
    await open("payments-prod");
    expect((await screen.findByRole("alert")).textContent).toMatch(/That did not work/);
    document.body.innerHTML = "";
  }
});

test("an account that the Azure CLI has changed to", async () => {
  go.Items.mockRejectedValue(trouble(Reason.OtherUser));
  const user = await open("payments-prod");
  go.Items.mockResolvedValue({ items: null, next: "" });
  go.UseCLI.mockResolvedValue(next({ ...ada, account: "grace@contoso.com" }));
  await user.click(await screen.findByRole("button", { name: "Continue with that account" }));
  expect(await screen.findByText("grace@contoso.com")).toBeTruthy();
  expect(screen.queryByRole("tab")).toBeNull();
});
