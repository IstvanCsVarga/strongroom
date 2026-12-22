import { act, screen, within } from "@testing-library/react";
import { expect, test } from "vitest";
import { Reason } from "./api";
import { go, nobody, trouble } from "./test/go";
import { later, start } from "./test/setup";

const settings = { theme: "system", clipboardSeconds: 30, pins: [], columns: ["expires", "updated"], appId: "", appTenant: "", updates: "tell", canInstall: true, fromStore: false, version: "2.0.0", demo: false, notice: "", folded: {}, paneWidths: {}, columnWidths: {}, rules: { app: false, updates: "", clipboardSeconds: 0, noFiles: false, unclear: "" } };
const hour = 60 * 60 * 1000;
const problem = trouble(Reason.Other, { message: "the signature does not match" }).cause as NonNullable<Awaited<ReturnType<typeof go.Update>>["problem"]>;

test("a newer version is announced, also to those who cannot sign in", async () => {
  go.Start.mockResolvedValue(nobody);
  go.Update.mockResolvedValue({ version: "2.1.0", ready: false, tried: false, problem: null });
  const user = start();
  expect((await screen.findByText(/2\.1\.0/)).textContent).toContain("Strongroom 2.1.0 is out");
  await user.click(screen.getByRole("button", { name: "What is new" }));
  expect(go.ShowUpdate).toHaveBeenCalledOnce();

  await user.click(screen.getByRole("button", { name: "Dismiss" }));
  expect(screen.queryByText(/2\.1\.0/)).toBeNull();
});

test("without a newer version, or an answer, nobody is bothered", async () => {
  go.Update.mockResolvedValue({ version: "", ready: false, tried: false, problem });
  start();
  await screen.findByRole("button", { name: "payments-prod" });
  await later(10);
  expect(go.Update).toHaveBeenCalledOnce();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(document.querySelector(".notice")).toBeNull();
});

// People leave it open for weeks. Go decides whether that takes a request.
test("a window that stays open hears of a new version", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  go.Update.mockResolvedValue({ version: "2.1.0", ready: false, tried: false, problem: null });
  await later(hour);
  await screen.findByText(/2\.1\.0 is out/);
  await user.click(screen.getByRole("button", { name: "Dismiss" }));
  await later(3 * hour);
  expect(screen.queryByText(/2\.1\.0 is out/)).toBeNull(); // once is enough
  go.Update.mockResolvedValue({ version: "2.1.1", ready: false, tried: false, problem: null });
  await later(hour);
  await screen.findByText(/2\.1\.1 is out/);
});

// Getting it ready can take a while, and somebody may be typing a secret by then.
test("a new version is installed first, and then the user restarts", async () => {
  go.Update.mockResolvedValue({ version: "2.1.0", ready: false, tried: false, problem: null });
  let fail!: (e: Error) => void;
  go.InstallUpdate.mockReturnValueOnce(new Promise((_, reject) => (fail = reject)));
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Install" }));
  await user.click(screen.getByRole("button", { name: "Installing…" }));
  expect(go.InstallUpdate).toHaveBeenCalledOnce();
  await act(async () => fail(trouble(Reason.Other, { message: "the disk is full" })));
  expect((await screen.findByRole("alert")).textContent).toBe("That did not work. The disk is full.");

  go.Update.mockResolvedValue({ version: "2.1.0", ready: true, tried: false, problem: null });
  await user.click(screen.getByRole("button", { name: "Install" }));
  expect(await screen.findByText("Strongroom 2.1.0 is ready. It starts the next time.")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(go.Restart).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Restart now" }));
  expect(go.Restart).toHaveBeenCalledOnce();
});

test("a new version can be installed from the settings, also by those who do not want to be told", async () => {
  go.Settings.mockResolvedValue({ ...settings, updates: "off" });
  go.LookForUpdate.mockResolvedValue({ version: "2.1.0", ready: false, tried: false, problem: null });
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Settings" }));
  const dialog = within(await screen.findByRole("dialog", { name: "Settings" }));
  await user.click(dialog.getByRole("button", { name: "Look now" }));
  go.InstallUpdate.mockRejectedValueOnce(trouble(Reason.Other, { message: "the disk is full" }));
  await user.click(await dialog.findByRole("button", { name: "Install" }));
  expect((await dialog.findByRole("alert")).textContent).toContain("The disk is full"); // where people look
  await user.click(await dialog.findByRole("button", { name: "Install" }));
  await user.click(await dialog.findByRole("button", { name: "Restart now" }));
  expect(go.Restart).toHaveBeenCalledOnce();
});

test("people hear of it if installing did not work", async () => {
  go.Update.mockResolvedValue({ version: "2.1.0", ready: false, tried: true, problem: null });
  start();
  expect(await screen.findByText("Strongroom 2.1.0 is out. Installing it did not work the last time.")).toBeTruthy();
  expect(screen.getByRole("button", { name: "Install" })).toBeTruthy();
  expect(screen.getByRole("button", { name: "What is new" })).toBeTruthy();
});

test("where Strongroom cannot replace itself, it only tells", async () => {
  go.Settings.mockResolvedValue({ ...settings, canInstall: false });
  go.Update.mockResolvedValue({ version: "2.1.0", ready: false, tried: false, problem: null });
  const user = start();
  await screen.findByText(/2\.1\.0 is out/);
  expect(screen.queryByRole("button", { name: "Install" })).toBeNull();
  await user.click(screen.getByRole("button", { name: "Settings" }));
  const select = await screen.findByRole<HTMLSelectElement>("combobox", { name: "New versions" });
  expect([...select.options].map((o) => o.textContent)).toEqual(["Tell me", "Never look for them"]);
});

// The Store tries every version before it brings it, so GitHub is not asked.
test("a copy from the Microsoft Store leaves new versions to the Store", async () => {
  go.Settings.mockResolvedValue({ ...settings, fromStore: true, canInstall: false });
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Settings" }));
  const dialog = within(await screen.findByRole("dialog", { name: "Settings" }));
  expect(dialog.getByText("New versions").nextElementSibling?.textContent).toBe("The Microsoft Store installs them.");
  expect(dialog.queryByRole("combobox", { name: "New versions" })).toBeNull();
  expect(dialog.queryByRole("button", { name: "Look now" })).toBeNull();
  await later(10);
  expect(go.Update).not.toHaveBeenCalled();
});

test("the settings say what is known about new versions", async () => {
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Settings" }));
  const dialog = within(await screen.findByRole("dialog", { name: "Settings" }));
  await user.click(dialog.getByRole("button", { name: "Look now" }));
  expect(await dialog.findByText("This is the newest version.")).toBeTruthy();

  go.LookForUpdate.mockResolvedValue({ version: "", ready: false, tried: false, problem });
  await user.click(dialog.getByRole("button", { name: "Look now" }));
  expect((await dialog.findByRole("alert")).textContent).toContain("The signature does not match");

  go.LookForUpdate.mockResolvedValue({ version: "2.1.0", ready: false, tried: false, problem: null });
  await user.click(dialog.getByRole("button", { name: "Look now" }));
  expect(await dialog.findByText(/2\.1\.0 is out/)).toBeTruthy();
  expect(dialog.queryByRole("alert")).toBeNull();
  await user.click(dialog.getByRole("button", { name: "What is new" }));
  expect(go.ShowUpdate).toHaveBeenCalledOnce();
});

// Go drops it then.
test("what is ready is not any more once the setting has changed", async () => {
  go.Update.mockResolvedValue({ version: "2.1.0", ready: false, tried: false, problem: null });
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Install" }));
  await screen.findByText(/2\.1\.0 is ready/);
  await user.click(screen.getByRole("button", { name: "Settings" }));
  go.Settings.mockResolvedValue({ ...settings, updates: "install" });
  await user.selectOptions(await screen.findByRole("combobox", { name: "New versions" }), "Install them when I quit");
  go.Settings.mockResolvedValue(settings);
  await user.selectOptions(await screen.findByRole("combobox", { name: "New versions" }), "Tell me");
  await screen.findAllByText(/2\.1\.0 is out/);
  expect(screen.queryByText(/is ready/)).toBeNull();
  expect(screen.queryByRole("button", { name: "Restart now" })).toBeNull();
});

test("nobody has to be told", async () => {
  const user = start();
  await user.click(await screen.findByRole("button", { name: "Settings" }));
  const select = await screen.findByRole<HTMLSelectElement>("combobox", { name: "New versions" });
  expect(select.selectedOptions[0].textContent).toBe("Tell me");
  expect(screen.getByText(/when it starts, and once a day/)).toBeTruthy();
  expect([...select.options].map((o) => o.textContent)).toEqual(["Install them when I quit", "Tell me", "Never look for them"]);
  go.Settings.mockResolvedValue({ ...settings, updates: "off" });
  const asked = go.Update.mock.calls.length;
  await user.selectOptions(select, "Never look for them");
  expect(go.SetUpdates).toHaveBeenCalledExactlyOnceWith("off");
  await later(10);
  expect(go.Update.mock.calls.length).toBe(asked + 1); // Go says that there is none
  expect(screen.getByText("To find them, Strongroom asks GitHub when you look.")).toBeTruthy();
});
