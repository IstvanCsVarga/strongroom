import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, test } from "vitest";
import { Kind, Reason, type Imported } from "./api";
import { cancelled, contents, go, item, trouble } from "./test/go";
import { later, open, start as launch } from "./test/setup";

const rows = () => screen.queryAllByRole("row").slice(1).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());
const box = () => within(screen.getByRole("dialog", { name: "Import secrets into payments-prod" }));
const choose = () => box().getByRole("button", { name: "Choose a file…" });
const nothing: Imported = { created: null, skipped: null, deleted: null, rest: null, failed: "", problem: null };

async function start() {
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "New secret" }));
  await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Import many from a file" }));
  return user;
}

test("secrets from a file are in the list afterwards", async () => {
  const user = await start();
  expect(screen.getAllByRole("dialog")).toHaveLength(1);
  let answer!: () => void;
  const real = go.ImportSecrets.getMockImplementation()!;
  go.ImportSecrets.mockImplementationOnce((vault) => new Promise((resolve) => (answer = () => resolve(real(vault)))) as never);
  await user.click(choose());
  await user.click(choose()); // once is enough
  expect(go.ImportSecrets).toHaveBeenCalledExactlyOnceWith("payments-prod");
  expect(box().getByRole("status").textContent).toBe("Importing…");
  await act(async () => answer());
  expect(box().getByRole("status").textContent).toMatch(/2 secrets were created.*The file still has all the values/);
  expect(box().queryByRole("button", { name: "Choose a file…" })).toBeNull();
  expect(document.activeElement).toBe(box().getByRole("button", { name: "Done" }));
  await waitFor(() => expect(rows()).toEqual(expect.arrayContaining(["smtp-login", "smtp-password"])));
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

test("people hear what was left as it is, and where an import has stopped", async () => {
  const user = await start();
  go.ImportSecrets.mockResolvedValueOnce({ created: ["a"], skipped: ["db-password"], deleted: ["old", "older"], rest: ["d", "e"], failed: "c", problem: trouble(Reason.Unsure).cause as never });
  await user.click(choose());
  const said = (await box().findByText("1 secret was created before it stopped at c.")).closest("[role=status]")!.textContent;
  expect(said).toMatch(/1 was there already and stays as it is: db-password\./);
  expect(said).toMatch(/2 were left out, because deleted secrets or certificates have their names: old, older\./);
  expect(said).toMatch(/2 were not tried: d, e\./);
  expect(box().getByRole("alert").textContent).toMatch(/may have been created/);
  // From here they can go on.
  await user.click(choose());
  expect(await box().findByText("2 secrets were created.")).toBeTruthy();
  expect(box().queryByRole("alert")).toBeNull();
});

test("nobody hears that nothing was created if that is not certain", async () => {
  const user = await start();
  go.ImportSecrets.mockResolvedValueOnce({ created: [], skipped: [], deleted: [], rest: ["b"], failed: "a", problem: trouble(Reason.Unsure).cause as never });
  await user.click(choose());
  expect(await box().findByText("It stopped at a.")).toBeTruthy();
  expect(box().queryByText(/No secrets were created/)).toBeNull();
  expect(box().getByText("1 was not tried: b.")).toBeTruthy();
  // Whoever signs in to something else has no trouble with a secret, and none was on its way.
  const meanwhile = trouble(Reason.Other, { message: "you have signed in to something else meanwhile" }).cause as never;
  go.ImportSecrets.mockResolvedValueOnce({ ...nothing, rest: ["a", "b"], problem: meanwhile });
  await user.click(choose());
  expect(await box().findByText("No secrets were created before it stopped.")).toBeTruthy();
  go.ImportSecrets.mockResolvedValueOnce({ ...nothing, created: ["a"], rest: ["b", "c"], problem: meanwhile });
  await user.click(choose());
  expect(await box().findByText("1 secret was created before it stopped.")).toBeTruthy();
  expect(box().getByText("2 were not tried: b, c.")).toBeTruthy();
});

test("nothing new in the file", async () => {
  const user = await start();
  go.ImportSecrets.mockResolvedValueOnce({ created: [], skipped: ["a", "b"], deleted: [], rest: [], failed: "", problem: null });
  await user.click(choose());
  expect(await box().findByText(/No secrets were created/)).toBeTruthy();
  expect(box().getByText(/2 were there already and stay as they are: a, b/)).toBeTruthy();
});

test("a file that is no use, and no file", async () => {
  const user = await start();
  go.ImportSecrets.mockRejectedValueOnce(trouble(Reason.Other, { message: "line 3: there is no value" }));
  await user.click(choose());
  expect((await box().findByRole("alert")).textContent).toContain("Line 3: there is no value");
  go.ImportSecrets.mockResolvedValueOnce(null);
  await user.click(choose());
  await waitFor(() => expect(box().queryByRole("alert")).toBeNull());
  expect(box().getByRole("status").textContent).toBe("");
  expect(choose()).toBeTruthy();
});

// What comes back without a word of Go's, such as a crash in Go, is no answer of Go's: nobody knows how far the import has come.
test("an import that ends without a word of Go's is one without a clear answer, and the list shows what the vault has then", async () => {
  const user = await start();
  go.ImportSecrets.mockImplementationOnce(async (vault) => {
    contents[vault] = [...contents[vault], item(Kind.Secret, "smtp-login")]; // one was created
    throw new Error("runtime error: index out of range");
  });
  await user.click(choose());
  expect((await box().findByRole("alert")).textContent).toMatch(/^It is not clear whether that worked\s*The secret may have been created\. To make sure and to go on, import the file once more/);
  await waitFor(() => expect(rows()).toContain("smtp-login"));
});

// Whoever closes the dialog would never hear what was created, and a change that is on its way would be cut off.
test("an import that runs stays in sight, and ends when people stop it", async () => {
  const user = await start();
  let answer!: (imported: Imported) => void;
  go.ImportSecrets.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)) as never);
  go.Creating.mockResolvedValue({ done: 12, of: 300 });
  await user.click(choose());
  expect(box().getByRole("status").textContent).toBe("Importing…");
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
  expect(cancelled).not.toContain("ImportSecrets");
  await act(async () => answer({ ...nothing, created: ["a"], rest: ["b", "c"] }));
  const said = box().getByRole("status").textContent;
  expect(said).toMatch(/^1 secret was created before you stopped it\./);
  expect(said).toMatch(/2 were not tried: b, c\./);
  expect(box().queryByText("12 of 300 so far.")).toBeNull();
  expect(document.activeElement).toBe(box().getByRole("button", { name: "Done" }));
  await waitFor(() => expect(rows()).toContain("half-way"));
  // From here they can go on. Or leave: now there is nothing to lose.
  expect(choose()).toBeTruthy();
  dialog.close();
  fireEvent(dialog, new Event("close"));
  expect(screen.queryByRole("dialog")).toBeNull();
});

// Giving up on Go would cut off the secret that is on its way, and nobody would know what has come of it.
test("the page does not give up on an import, whatever takes its dialog away", async () => {
  const user = await start();
  go.ImportSecrets.mockImplementationOnce(() => new Promise(() => {}));
  await user.click(choose());
  cleanup();
  expect(cancelled).not.toContain("ImportSecrets");
});

// What Go has said of one import is not about the next, which may still be at the file.
test("an import starts without the progress of the one before", async () => {
  const user = await start();
  let answer!: (imported: Imported) => void;
  go.ImportSecrets.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)) as never);
  go.Creating.mockResolvedValue({ done: 3, of: 4 });
  await user.click(choose());
  expect(await box().findByText("3 of 4 so far.")).toBeTruthy();
  await act(async () => answer({ ...nothing, created: ["a", "b", "c"], rest: ["d"] }));
  expect(box().queryByText(/so far/)).toBeNull();
  go.ImportSecrets.mockImplementationOnce(() => new Promise(() => {}));
  go.Creating.mockImplementationOnce(() => new Promise(() => {})); // Go has not said anything of this one yet
  go.Creating.mockResolvedValue({ done: 0, of: 0 });
  await user.click(choose());
  expect(box().getByRole("status").textContent).toBe("Importing…");
  expect(box().queryByText(/so far/)).toBeNull();
  // Nor is there a number before the first secret is on its way.
  await later(600);
  expect(go.Creating.mock.calls.length).toBeGreaterThan(2);
  expect(box().queryByText(/so far/)).toBeNull();
});

// A vault that Azure does not list opens when Go says yes to it, and that can be while an import runs in another tab.
test("an import that runs stays in sight when another vault opens meanwhile", async () => {
  go.Settings.mockResolvedValue({ ...(await go.Settings()), pins: ["build-agents"] });
  let allow!: (yes: boolean) => void;
  go.AllowVault.mockImplementationOnce(() => new Promise((resolve) => (allow = resolve)) as never);
  const user = await open("payments-prod");
  await user.click(screen.getByRole("button", { name: "build-agents" }));
  await user.click(await screen.findByRole("button", { name: "New secret" }));
  await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Import many from a file" }));
  let answer!: (imported: Imported) => void;
  go.ImportSecrets.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)) as never);
  await user.click(choose());
  await act(async () => allow(true));
  expect(screen.getByRole("tab", { name: "build-agents, not looked at yet" })).toBeTruthy();
  expect(box().getByRole("status").textContent).toBe("Importing…");
  expect(box().getByRole("button", { name: "Stop" })).toBeTruthy();
  expect(cancelled).not.toContain("ImportSecrets");
  await act(async () => answer({ ...nothing, created: ["a", "b"] }));
  expect(box().getByRole("status").textContent).toMatch(/^2 secrets were created\./);
  await user.click(box().getByRole("button", { name: "Done" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

// So does the vault that a search has found, once Azure's list of vaults is there.
test("an import that runs stays in sight when a search opens its vault late", async () => {
  go.Settings.mockResolvedValue({ ...(await go.Settings()), pins: ["build-agents"] });
  const listed = go.Vaults.getMockImplementation()!;
  let list!: () => void;
  go.Vaults.mockImplementation(() => new Promise((resolve) => (list = () => resolve(listed()))) as never);
  const user = launch();
  await user.click(await screen.findByRole("button", { name: "build-agents" }));
  // The vault takes the keyboard once it is in view, a moment later. What is typed before that follows it there.
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Find in build-agents" })));
  await user.type(screen.getByRole("searchbox", { name: "Find a vault" }), "payments{Enter}");
  await later(100);
  await user.click(await screen.findByRole("button", { name: "New secret" }));
  await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Import many from a file" }));
  go.ImportSecrets.mockImplementationOnce(() => new Promise(() => {}));
  const running = () => within(screen.getByRole("dialog", { name: "Import secrets into build-agents" }));
  await user.click(running().getByRole("button", { name: "Choose a file…" }));
  await act(async () => list());
  expect((await screen.findByRole("tab", { name: "payments-prod, not looked at yet" })).getAttribute("aria-selected")).toBe("false"); // it waits there
  expect(running().getByRole("status").textContent).toBe("Importing…");
  expect(running().getByRole("button", { name: "Stop" })).toBeTruthy();
});

test("before an import runs, the dialog closes as any other", async () => {
  const user = await start();
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  expect(fireEvent(dialog, new Event("cancel", { cancelable: true }))).toBe(true);
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.StopCreating).not.toHaveBeenCalled();
  expect(go.Creating).not.toHaveBeenCalled();
});

// Go answers with nothing if people stop it before it could ask them. Nothing is on its way then, and the window does not say that something is.
test("an import that people stop before the question says that nothing was created", async () => {
  const user = await start();
  let answer!: (imported: null) => void;
  go.ImportSecrets.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)) as never);
  await user.click(choose());
  await user.click(box().getByRole("button", { name: "Stop" }));
  expect(box().getByRole("status").textContent).toBe("Stopping…");
  await act(async () => answer(null));
  expect(box().getByRole("status").textContent).toBe("No secrets were created before you stopped it.");
  expect(box().getByRole("button", { name: "Cancel" })).toBeTruthy();
  // The next one starts without a wish to stop, and that was not about it.
  let fail!: (e: Error) => void;
  go.ImportSecrets.mockImplementationOnce(() => new Promise((_, reject) => (fail = reject)) as never);
  await user.click(choose());
  expect(box().getByRole("status").textContent).toBe("Importing…");
  expect(box().getByRole("button", { name: "Stop" }).getAttribute("aria-disabled")).toBe("false");
  // Whatever else has ended it is said in its own words.
  await user.click(box().getByRole("button", { name: "Stop" }));
  await act(async () => fail(trouble(Reason.Other, { message: "line 3: there is no value" })));
  expect(box().getByRole("alert").textContent).toContain("Line 3: there is no value");
  expect(box().getByRole("status").textContent).toBe("");
});
