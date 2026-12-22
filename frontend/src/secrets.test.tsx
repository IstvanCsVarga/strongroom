import { act, createEvent, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi, type Mock } from "vitest";
import { Kind, Reason } from "./api";
import { cancelled, contents, days, go, item, trouble } from "./test/go";
import { later, open, start } from "./test/setup";

const shown = () => document.body.innerHTML.includes("value of");
const status = () => within(screen.getByRole("complementary", { name: "Clipboard" })).getByRole("status").textContent;

test("copying a secret never brings it into the window", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  expect(go.Copy).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password", "", "");
  await waitFor(() => expect(status()).toBe("db-password from payments-prod is on the clipboard."));
  await user.keyboard("{Control>}{Shift>}c{/Shift}{/Control}");
  expect(go.Copy).toHaveBeenCalledTimes(2);
  await user.click(within(screen.getByRole("row", { name: /^api-token/ })).getByRole("button", { name: "Copy api-token" }));
  expect(go.Copy).toHaveBeenLastCalledWith("payments-prod", "api-token", "", "");
  expect(screen.getByRole("region", { name: "db-password" })).toBeTruthy(); // and it is still the one selected
  expect(go.Reveal).not.toHaveBeenCalled();
});

// "I keep getting @Microsoft.KeyVault(…) wrong." Go makes the address, and the value has no part in it.
test("the details copy an item's address, and for a secret what an App Service takes", async () => {
  // Go has no answer to this call. What the page gets in its place is not for it to read.
  go.CopyAddress.mockResolvedValue({} as never);
  // Which version is the current one is only known with the list of versions.
  let versions!: () => void;
  const real = go.Versions.getMockImplementation()!;
  go.Versions.mockImplementationOnce((...args) => new Promise((resolve) => (versions = () => resolve(real(...args)))) as never);
  const user = await open("payments-prod", "db-password");
  const withVersion = await screen.findByRole("button", { name: "Copy address with version" });
  expect(withVersion.getAttribute("aria-disabled")).toBe("true");
  await user.click(withVersion);
  expect(go.CopyAddress).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Copy address" }));
  expect(go.CopyAddress).toHaveBeenLastCalledWith("payments-prod", Kind.Secret, "db-password", "", false);
  await waitFor(() => expect(status()).toBe("The address of db-password is on the clipboard."));
  await waitFor(() => expect(go.Versions).toHaveBeenCalled());
  await act(async () => versions());
  await screen.findByRole("group", { name: "Versions" });
  expect(withVersion.getAttribute("aria-disabled")).toBe("false");
  await user.click(withVersion);
  expect(go.CopyAddress).toHaveBeenLastCalledWith("payments-prod", Kind.Secret, "db-password", "2".repeat(32), false);
  // An address with a version stays with that version, and the note says so.
  await waitFor(() => expect(status()).toBe("The address of db-password with its version is on the clipboard."));
  await user.click(screen.getByRole("button", { name: "Copy address as reference for an App Service" }));
  expect(go.CopyAddress).toHaveBeenLastCalledWith("payments-prod", Kind.Secret, "db-password", "", true);
  await waitFor(() => expect(status()).toBe("The reference to db-password is on the clipboard."));
  // It is no secret, so nothing is to be cleared, and the note leaves by itself.
  expect(screen.queryByRole("button", { name: "Clear now" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Dismiss" })).toBeNull();
  await later(3000);
  expect(status()).toBe("The reference to db-password is on the clipboard.");
  await later(2000);
  expect(status()).toBe("");

  // Whoever looks at an older version gets the address of that one.
  await user.click(within(screen.getByRole("group", { name: "Versions" })).getAllByRole("button")[1]);
  expect(screen.queryByRole("button", { name: "Copy address with version" })).toBeNull();
  await user.click(screen.getByRole("button", { name: "Copy address" }));
  expect(go.CopyAddress).toHaveBeenLastCalledWith("payments-prod", Kind.Secret, "db-password", "1".repeat(32), false);
  await user.click(screen.getByRole("button", { name: "Copy address as reference for an App Service" }));
  expect(go.CopyAddress).toHaveBeenLastCalledWith("payments-prod", Kind.Secret, "db-password", "1".repeat(32), true);
  await waitFor(() => expect(status()).toBe("The reference to db-password with its version is on the clipboard."));

  // Only a secret has such a reference.
  await user.click(screen.getByRole("row", { name: /^signing\b/ }));
  await user.click(await screen.findByRole("button", { name: "Copy address" }));
  expect(go.CopyAddress).toHaveBeenLastCalledWith("payments-prod", Kind.Key, "signing", "", false);
  expect(screen.queryByRole("button", { name: "Copy address as reference for an App Service" })).toBeNull();
  expect(go.Copy).not.toHaveBeenCalled();
  expect(go.Reveal).not.toHaveBeenCalled();
});

test("an address that cannot be copied says why", async () => {
  const user = await open("payments-prod", "db-password");
  go.CopyAddress.mockRejectedValue(trouble(Reason.Other, { message: "there is no clipboard" }));
  await user.click(await screen.findByRole("button", { name: "Copy address" }));
  expect(await within(screen.getByRole("complementary", { name: "Clipboard" })).findByText(/there is no clipboard/i)).toBeTruthy();
});

test("a secret that waits to be cleared keeps its note until an address has replaced it", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(status()).toMatch(/^db-password from payments-prod is on the clipboard\./));
  // An address that did not get there has replaced nothing.
  go.CopyAddress.mockRejectedValueOnce(trouble(Reason.Other, { message: "there is no clipboard" }));
  await user.click(screen.getByRole("button", { name: "Copy address" }));
  const bar = within(screen.getByRole("complementary", { name: "Clipboard" }));
  expect(await bar.findByText(/there is no clipboard/i)).toBeTruthy();
  expect(status()).toMatch(/^db-password from payments-prod is still on the clipboard\./);
  expect(bar.getByRole("button", { name: "Clear now" })).toBeTruthy();
  // One that did has: the secret is gone from there, and with it what was to be cleared.
  await user.click(screen.getByRole("button", { name: "Copy address" }));
  await waitFor(() => expect(status()).toBe("The address of db-password is on the clipboard."));
  expect(bar.queryByRole("button", { name: "Clear now" })).toBeNull();
  expect(bar.queryByText(/Cleared in/)).toBeNull();
  expect(bar.queryByRole("alert")).toBeNull();
});

// A line that ends in the middle of "secrets" reads as two words. The address is as it was, for the eye and for a copy.
test("the address in the details says where a line may end, and that is after a slash", async () => {
  const user = await open("payments-prod", "db-password");
  const address = () => screen.getByText("Identifier").closest("div")!.querySelector("code")!;
  expect(address().innerHTML).toBe("https://payments-prod.vault.azure.net/<wbr>secrets/<wbr>db-password");
  expect(address().textContent).toBe("https://payments-prod.vault.azure.net/secrets/db-password");
  await user.click(within(await screen.findByRole("group", { name: "Versions" })).getAllByRole("button")[1]);
  expect(address().innerHTML).toBe(`https://payments-prod.vault.azure.net/<wbr>secrets/<wbr>db-password/<wbr>${"1".repeat(32)}`);
});

test("a secret is hidden until somebody asks, and again after 30 seconds", async () => {
  const user = await open("payments-prod", "db-password");
  expect(await screen.findByRole("button", { name: "Show value" })).toBeTruthy();
  expect(go.Reveal).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Show value" }));
  expect(await screen.findByText("value of db-password")).toBeTruthy();
  await later(28_000);
  expect(shown()).toBe(true);
  await later(3000);
  expect(shown()).toBe(false);
});

test("copying something else by hand is left to the browser once the value is hidden", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  await screen.findByText("value of db-password");
  await user.click(screen.getByRole("button", { name: "Hide value" }));
  getSelection()!.selectAllChildren(document.body);
  const copy = createEvent.copy(document.body);
  fireEvent(document.body, copy);
  expect(copy.defaultPrevented).toBe(false);
  expect(go.Copy).not.toHaveBeenCalled();
});

test("a shown secret is gone as soon as the user turns to something else", async () => {
  const user = await open("payments-prod", "db-password");
  const show = async () => {
    await user.click(await screen.findByRole("button", { name: "Show value" }));
    await waitFor(() => expect(shown()).toBe(true));
  };
  await show();
  await user.click(screen.getByRole("button", { name: "Hide value" }));
  expect(shown()).toBe(false);

  await show();
  await user.click(screen.getByRole("row", { name: /^api-token/ }));
  expect(shown()).toBe(false);

  await show();
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  expect(shown()).toBe(false);
  await user.click(screen.getByRole("tab", { name: "payments-prod" }));
  expect(shown()).toBe(false);

  await show();
  vi.spyOn(document, "hidden", "get").mockReturnValue(true);
  act(() => void document.dispatchEvent(new Event("visibilitychange")));
  expect(shown()).toBe(false);
  vi.restoreAllMocks();
});

test("a value that arrives too late is not shown", async () => {
  let arrive!: (value: string) => void;
  go.Reveal.mockImplementation(() => new Promise((resolve) => (arrive = resolve)));
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  await user.click(screen.getByRole("row", { name: /^api-token/ }));
  await act(async () => arrive("value of db-password"));
  expect(shown()).toBe(false);

  // Somebody came by, and the window was hidden just in time.
  await user.click(screen.getByRole("row", { name: /^db-password/ }));
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
  act(() => void document.dispatchEvent(new Event("visibilitychange")));
  hidden.mockReturnValue(false);
  await act(async () => arrive("value of db-password"));
  expect(shown()).toBe(false);
  vi.restoreAllMocks();
});

// The browser would put it there unmarked and for good. It asks the element
// where the selection starts, and that can be outside of the value.
test("copying a shown secret by hand goes through the app", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  const value = await screen.findByText("value of db-password");
  const name = screen.getByRole("heading", { name: "db-password" });
  const link = screen.getByText(/vault\.azure\.net/);
  const copies = (how: "copy" | "cut") => {
    const at = getSelection()!.anchorNode ?? document.body;
    const e = createEvent[how](at);
    fireEvent(at, e);
    return e.defaultPrevented;
  };
  const [text, title, address] = [value, name, link].map((e) => e.firstChild!);
  for (const [select, part] of [
    [() => getSelection()!.setBaseAndExtent(text, 0, text, 20), ""],
    [() => getSelection()!.setBaseAndExtent(text, 12, text, 20), "password"],
    [() => getSelection()!.setBaseAndExtent(text, 20, text, 12), "password"], // dragged to the left
    [() => getSelection()!.setBaseAndExtent(title, 3, text, 5), "value"],
    [() => getSelection()!.setBaseAndExtent(text, 12, address, 7), "password"],
    [() => getSelection()!.setBaseAndExtent(title, 0, address, 7), ""],
    [() => getSelection()!.selectAllChildren(document.body), ""],
    [() => (getSelection()!.removeAllRanges(), value.focus()), ""], // there with the keyboard
  ] as const) {
    select();
    for (const how of ["copy", "cut"] as const) {
      go.Copy.mockClear();
      expect(copies(how), `${select}`).toBe(true);
      expect(go.Copy, `${select}`).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password", "", part);
    }
  }
  // The rest is no secret.
  go.Copy.mockClear();
  value.blur();
  for (const select of [
    () => getSelection()!.selectAllChildren(name),
    () => getSelection()!.setBaseAndExtent(title, 0, value, 0), // what three clicks on the name select
    () => getSelection()!.selectAllChildren(link),
    () => getSelection()!.removeAllRanges(),
  ]) {
    select();
    expect(copies("copy"), `${select}`).toBe(false);
  }
  expect(go.Copy).not.toHaveBeenCalled();
  // macOS offers to search the web for a selected text, or to translate it.
  const menu = createEvent.contextMenu(value);
  fireEvent(value, menu);
  expect(menu.defaultPrevented).toBe(true);
});

test("copying a part is called that", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  const value = await screen.findByText("value of db-password");
  getSelection()!.setBaseAndExtent(value.firstChild!, 12, value.firstChild!, 20);
  fireEvent.copy(value);
  await waitFor(() => expect(status()).toBe("db-password from payments-prod (only a part) is on the clipboard."));
});

test("the clipboard's countdown, and clearing it early", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  expect(await screen.findByText(/30 s/)).toBeTruthy();
  await later(10_000);
  expect(screen.getByText(/20 s/)).toBeTruthy();
  go.ClearClipboard.mockRejectedValueOnce(trouble(Reason.Other, { message: "another app is using the clipboard" }));
  await user.click(screen.getByRole("button", { name: "Clear now" }));
  expect(await screen.findByText(/Another app is using the clipboard/)).toBeTruthy();
  expect(status()).toMatch(/db-password from payments-prod is still on the clipboard/);
  await user.click(screen.getByRole("button", { name: "Clear now" }));
  await waitFor(() => expect(status()).not.toMatch(/db-password/));

  await user.click(screen.getByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(status()).toMatch(/db-password/));
  await later(29_000);
  go.OnClipboard.mockResolvedValue(false);
  await later(2000);
  expect(status()).not.toMatch(/db-password/);
});

// On Windows, another app can keep the clipboard to itself for a while.
test("a secret that should be gone by now and is not", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(status()).toMatch(/is on the clipboard/));
  await later(31_000);
  expect(status()).toBe("db-password from payments-prod is on the clipboard."); // Go may need a moment
  await later(9000);
  expect(status()).toBe("db-password from payments-prod is still on the clipboard. It could not be cleared yet.");
  expect(screen.queryByText(/Cleared in/)).toBeNull();
  expect(screen.getByRole("button", { name: "Clear now" })).toBeTruthy();
  go.OnClipboard.mockResolvedValue(false);
  await later(1000);
  expect(status()).toBe("");
});

// A window that nobody sees gets no time, and neither does a computer asleep.
test("coming back to the window raises no false alarm", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(status()).toMatch(/is on the clipboard/));
  let answer!: (there: boolean) => void;
  go.OnClipboard.mockImplementation(() => new Promise((resolve) => (answer = resolve)));
  vi.setSystemTime(Date.now() + 120_000);
  await later(300);
  expect(status()).toBe("db-password from payments-prod is on the clipboard.");
  await act(async () => answer(false));
  expect(status()).toBe("");
});

test("the bar goes away once something else is on the clipboard", async () => {
  const user = await open("payments-prod", "db-password");
  for (const seconds of [30, 0]) {
    go.Copy.mockResolvedValue(seconds);
    go.OnClipboard.mockResolvedValue(true);
    await user.click(await screen.findByRole("button", { name: "Copy value" }));
    await waitFor(() => expect(status()).toMatch(/db-password/));
    await later(5000);
    expect(status()).toMatch(/db-password/);
    go.OnClipboard.mockResolvedValue(false);
    await later(1100);
    expect(status()).toBe("");
  }
});

test("news about an earlier copy do not hide the later one", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(status()).toMatch(/db-password/));
  let gone!: (there: boolean) => void;
  let cleared!: () => void;
  go.OnClipboard.mockImplementationOnce(() => new Promise((resolve) => (gone = resolve)));
  go.ClearClipboard.mockImplementationOnce(() => new Promise((resolve) => (cleared = resolve)));
  await later(1100);
  await user.click(screen.getByRole("button", { name: "Clear now" }));
  await user.click(screen.getByRole("button", { name: "Copy api-token" }));
  await waitFor(() => expect(status()).toMatch(/api-token/));
  await act(async () => (gone(false), cleared()));
  expect(status()).toBe("api-token from payments-prod is on the clipboard.");
});

/** facts is what the panel says about the open item. */
const facts = () => screen.getByRole("region", { name: "db-password" }).querySelector("dl")!.textContent;
const versions = () => within(screen.getByRole("group", { name: "Versions" })).getAllByRole("button");
const at = (time: string) => new Date(time).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });

// Somebody may have changed the secret since the vault was opened.
test("refreshing shows the new version with its own facts, and hides the old value", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  await waitFor(() => expect(shown()).toBe(true));
  await waitFor(() => expect(versions()).toHaveLength(2));
  const old = contents["payments-prod"][0];
  const now = { ...old, created: days(-0.5), updated: days(-0.5), expires: days(90) };
  contents["payments-prod"][0] = now;
  let arrive!: () => void;
  go.Versions.mockImplementation(async () => {
    await new Promise<void>((resolve) => (arrive = resolve));
    return [{ ...now, version: "3".repeat(32) }, { ...old, version: "2".repeat(32) }];
  });
  await user.keyboard("{F5}");
  await waitFor(() => expect(facts()).toContain(at(now.created!)));
  expect(facts()).toContain(at(now.expires!));
  expect(shown()).toBe(false);
  expect(versions()).toHaveLength(2); // they stay until the new ones are there
  await later(200);
  await act(async () => arrive());
  expect(versions()[0].title).toBe("3".repeat(32));
  expect(facts()).toContain(at(now.expires!));
});

// The list of the vault can be older than that of the versions.
test("a version that the vault's list does not know yet", async () => {
  const [old] = contents["payments-prod"];
  const now = { ...old, version: "3".repeat(32), created: days(-0.5), updated: days(-0.5), expires: days(90) };
  go.Versions.mockResolvedValue([now, { ...old, version: "2".repeat(32) }]);
  await open("payments-prod", "db-password");
  await waitFor(() => expect(facts()).toContain(at(now.expires!)));
  expect(facts()).toContain(at(now.created!));
});

test("an older version keeps its own facts, also if its neighbours cannot be read", async () => {
  const expired = { ...contents["payments-prod"][0], version: "1".repeat(32), created: days(-400), updated: days(-400), expires: days(-30) };
  go.Versions.mockResolvedValue([{ ...contents["payments-prod"][0], version: "2".repeat(32) }, expired]);
  const user = await open("payments-prod", "db-password");
  await screen.findByRole("group", { name: "Versions" });
  await user.click(versions()[1]);
  expect(facts()).toContain(at(expired.expires));
  go.Versions.mockRejectedValue(trouble(Reason.Unreachable));
  await user.keyboard("{F5}");
  expect(await screen.findByText("No answer from payments-prod")).toBeTruthy();
  expect(facts()).toContain(at(expired.expires));
  expect(facts()).toContain("1".repeat(32));
});

// Azure's list does not say which of two versions from the same second is the
// current one, so the first one is not taken for it.
test("each version gives its own value", async () => {
  const user = await open("payments-prod", "db-password");
  await screen.findByRole("group", { name: "Versions" });
  expect(versions().map((v) => v.getAttribute("aria-pressed"))).toEqual(["true", "false"]);
  for (const [i, version] of ["2".repeat(32), "1".repeat(32)].entries()) {
    await user.click(versions()[i]);
    expect(versions()[i].getAttribute("aria-pressed")).toBe("true");
    await user.click(screen.getByRole("button", { name: "Show value" }));
    expect(await screen.findByText(`value of db-password at ${version.slice(0, 4)}`)).toBeTruthy();
    expect(facts()).toContain(version);
  }
  await user.click(versions()[0]);
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(status()).toBe("db-password from payments-prod is on the clipboard.")); // it is not an older one
});

test("the open version shows what has changed about it", async () => {
  const user = await open("payments-prod", "db-password");
  await screen.findByRole("group", { name: "Versions" });
  await user.click(versions()[1]);
  const panel = screen.getByRole("region", { name: "db-password" });
  expect(within(panel).queryByText("Disabled")).toBeNull();
  const [now] = contents["payments-prod"];
  go.Versions.mockResolvedValue([{ ...now, version: "2".repeat(32) }, { ...now, version: "1".repeat(32), enabled: false }]);
  await user.keyboard("{F5}");
  expect(await within(panel).findByText("Disabled")).toBeTruthy();
});

test.each([
  ["signing", go.KeyDetails],
  ["pay", go.CertificateDetails],
])("the public part of %s is that of the open version, and as it is now", async (name, details) => {
  const user = await open("payments-prod", name);
  await screen.findByDisplayValue(/BEGIN/);
  await user.keyboard("{F5}");
  await waitFor(() => expect(details).toHaveBeenCalledTimes(2));
  await screen.findByRole("group", { name: "Versions" });
  (details as Mock).mockReturnValue(new Promise(() => {}));
  await user.click(versions()[1]);
  expect(screen.queryByDisplayValue(/BEGIN/)).toBeNull(); // until that of the older one is there
  await waitFor(() => expect(details).toHaveBeenLastCalledWith("payments-prod", name, "1".repeat(32)));
});

test("every tag is listed with its whole name", async () => {
  const long = "a-tag-with-a-name-that-is-longer-than-the-panel-is-wide";
  contents["payments-prod"][0].tags = { "do-not-rotate": "", owner: "ada", [long]: "x" };
  await open("payments-prod", "db-password");
  const tags = [...(await screen.findByRole("heading", { name: "Tags" })).nextElementSibling!.querySelectorAll("dt")];
  expect(tags.map((t) => t.textContent)).toEqual(["do-not-rotate", "owner", long]);
});

test("a copy that is never cleared says so", async () => {
  go.Copy.mockResolvedValue(0);
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(status()).toMatch(/stays .* until you copy something else/));
  expect(screen.queryByRole("button", { name: "Clear now" })).toBeNull();
  await later(3600_000);
  expect(status()).toMatch(/db-password/);
});

test("only the last of several copies is reported", async () => {
  const answers: ((e?: Error) => void)[] = [];
  go.Copy.mockImplementation(() => new Promise((resolve, reject) => answers.push((e) => (e ? reject(e) : resolve(30)))));
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  await user.click(screen.getByRole("button", { name: "Copy api-token" }));
  await act(async () => answers[1]());
  expect(status()).toMatch(/api-token from payments-prod is on the clipboard/);
  await act(async () => answers[0](trouble(Reason.Other)));
  expect(status()).toMatch(/api-token from payments-prod is on the clipboard/);
  expect(screen.queryByRole("alert")).toBeNull();

  // The first one worked just before the second one was asked for, and that fails.
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  await user.click(screen.getByRole("button", { name: "Copy old-token" }));
  await act(async () => answers[2]());
  expect(status()).toBe("Copying old-token… db-password from payments-prod is still on the clipboard.");
  await act(async () => answers[3](trouble(Reason.Disabled)));
  expect(status()).toBe("db-password from payments-prod is still on the clipboard.");

  // Both worked, and the first answer got held up on its way here.
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  await user.click(screen.getByRole("button", { name: "Copy api-token" }));
  await act(async () => answers[5]());
  await act(async () => answers[4]());
  expect(status()).toMatch(/api-token from payments-prod is on the clipboard/);
});

test("a copy that fails leaves the earlier one, and the bar says so", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  await screen.findByText(/30 s/);
  go.Copy.mockRejectedValueOnce(trouble(Reason.Disabled));
  await user.click(screen.getByRole("button", { name: "Copy old-token" }));
  expect(await screen.findByText("This version is disabled")).toBeTruthy();
  expect(status()).toBe("db-password from payments-prod is still on the clipboard.");
  await later(5000);
  expect(screen.getByText(/2[45] s/)).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Dismiss" }));
  expect(screen.queryByText("This version is disabled")).toBeNull();
  expect(status()).toBe("db-password from payments-prod is on the clipboard.");
  go.Copy.mockRejectedValueOnce(trouble(Reason.Disabled));
  await user.click(screen.getByRole("button", { name: "Copy old-token" }));
  await user.click(screen.getByRole("button", { name: "Clear now" }));
  expect(go.ClearClipboard).toHaveBeenCalledOnce();
  await waitFor(() => expect(status()).toBe(""));
  expect(screen.getByText("This version is disabled")).toBeTruthy(); // that is about another one
});

test("a copy that fails does not look like one that worked", async () => {
  go.Copy.mockRejectedValue(trouble(Reason.Disabled));
  const user = await open("payments-prod", "old-token");
  await user.click(await screen.findByRole("button", { name: "Copy value" }));
  expect(await screen.findByText("This version is disabled")).toBeTruthy();
  expect(status()).not.toMatch(/on the clipboard/);
});

test("an older version is shown and copied when it is selected", async () => {
  const user = await open("payments-prod", "db-password");
  const versions = await screen.findByRole("group", { name: "Versions" });
  await user.click(within(versions).getAllByRole("button")[1]);
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  expect(go.Copy).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password", "1".repeat(32), "");
  await waitFor(() => expect(status()).toBe("db-password from payments-prod (only an older version) is on the clipboard."));
  await user.keyboard("{Control>}{Shift>}c{/Shift}{/Control}");
  expect(go.Copy.mock.lastCall).toEqual(["payments-prod", "db-password", "1".repeat(32), ""]);
  expect(go.Copy).toHaveBeenCalledTimes(2);
  await user.click(screen.getByRole("button", { name: "Show value" }));
  expect(await screen.findByText("value of db-password at 1111")).toBeTruthy();
  await user.click(within(versions).getAllByRole("button")[0]);
  expect(shown()).toBe(false);
});

// On a busy computer, the rest of React's work comes noticeably later.
test("the browser cannot copy a value in the moment it appears either", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  await user.click(await screen.findByRole("button", { name: "Hide value" }));
  const refused: boolean[] = [];
  const look = new MutationObserver(() => {
    const value = document.querySelector("pre");
    if (!value) return;
    getSelection()!.selectAllChildren(value);
    refused.push(!value.dispatchEvent(new Event("copy", { bubbles: true, cancelable: true })));
  });
  look.observe(document.body, { subtree: true, childList: true });
  go.Reveal.mockReturnValue(new Promise((done) => setTimeout(done, 50, "hunter2")));
  await user.click(screen.getByRole("button", { name: "Show value" }));
  await screen.findByText("hunter2");
  look.disconnect();
  expect(refused[0]).toBe(true);
});

test("an older version is also copied by hand, and called that as soon as it is one", async () => {
  const user = await open("payments-prod", "db-password");
  await screen.findByRole("group", { name: "Versions" });
  const copy = async (of: RegExp) => {
    const value = await screen.findByText(of);
    getSelection()!.selectAllChildren(value);
    fireEvent.copy(value);
  };
  await user.click(versions()[1]);
  await user.click(screen.getByRole("button", { name: "Show value" }));
  await copy(/at 1111/);
  expect(go.Copy).toHaveBeenLastCalledWith("payments-prod", "db-password", "1".repeat(32), "");
  await waitFor(() => expect(status()).toBe("db-password from payments-prod (only an older version) is on the clipboard."));

  // The current one is shown when somebody else saves a newer one.
  await user.click(versions()[0]);
  await user.click(screen.getByRole("button", { name: "Show value" }));
  await copy(/at 2222/);
  await waitFor(() => expect(status()).toBe("db-password from payments-prod is on the clipboard."));
  const now = { ...contents["payments-prod"][0], created: days(0), updated: days(0) };
  go.Versions.mockResolvedValue([{ ...now, version: "3".repeat(32) }, { ...now, version: "2".repeat(32), created: days(-300) }]);
  await user.keyboard("{F5}");
  await waitFor(() => expect(versions()[0].title).toBe("3".repeat(32)));
  await copy(/at 2222/);
  expect(go.Copy).toHaveBeenLastCalledWith("payments-prod", "db-password", "2".repeat(32), "");
  await waitFor(() => expect(status()).toBe("db-password from payments-prod (only an older version) is on the clipboard."));
});

test("asking twice for a value, and after a failure", async () => {
  const user = await open("payments-prod", "db-password");
  const show = async () => user.click(await screen.findByRole("button", { name: "Show value" }));
  go.Reveal.mockReturnValue(new Promise(() => {}));
  await show();
  await show();
  expect(cancelled).toEqual(["Reveal"]);
  expect(screen.queryByRole("alert")).toBeNull(); // giving up on the first one is no failure
  go.Reveal.mockRejectedValueOnce(trouble(Reason.Throttled));
  await show();
  expect(await screen.findByText("Azure asks you to slow down")).toBeTruthy();
  await show();
  expect(screen.queryByRole("alert")).toBeNull();
});

// Enter presses a button when it goes down, and again and again while it is held. The keyboard can come to these
// two buttons by itself, when what had it goes away, and the key may still be down from that.
test("a key that is still down neither copies a value nor shows it", async () => {
  await open("payments-prod", "db-password");
  const enter = (repeat: boolean) => {
    const on = document.activeElement!;
    if (fireEvent.keyDown(on, { key: "Enter", code: "Enter", repeat })) fireEvent.click(on);
  };
  const copy = await screen.findByRole("button", { name: "Copy value" });
  const show = screen.getByRole("button", { name: "Show value" });
  for (const button of [copy, show]) {
    act(() => button.focus());
    enter(true);
    enter(true);
    // Tab still leads on.
    expect(fireEvent.keyDown(button, { key: "Tab", code: "Tab", repeat: true })).toBe(true);
  }
  expect(go.Copy).not.toHaveBeenCalled();
  expect(go.Reveal).not.toHaveBeenCalled();
  // Once the key has come up, it is a new press.
  enter(false);
  expect(go.Reveal).toHaveBeenCalledOnce();
  act(() => copy.focus());
  enter(false);
  expect(go.Copy).toHaveBeenCalledOnce();
});

// One press is one action. Enter presses again and again while it is held, and the keyboard can have gone on
// to another button by then: nobody has pressed the key for that one, whatever it does.
test("a key that is still down presses nothing in the window a second time", async () => {
  await open("payments-prod", "db-password");
  const enter = (repeat: boolean) => {
    const on = document.activeElement!;
    if (fireEvent.keyDown(on, { key: "Enter", code: "Enter", repeat })) fireEvent.click(on);
  };
  const row = within(screen.getByRole("row", { name: /^api-token/ })).getByRole("button", { name: "Copy api-token" });
  const refresh = screen.getByRole("button", { name: "Refresh" });
  const remove = screen.getByRole("button", { name: "Delete secret" });
  const read = go.Items.mock.calls.length;
  for (const button of [row, refresh, remove]) {
    act(() => button.focus());
    enter(true);
    enter(true);
    // Tab still leads on.
    expect(fireEvent.keyDown(button, { key: "Tab", code: "Tab", repeat: true })).toBe(true);
  }
  expect(go.Copy).not.toHaveBeenCalled();
  expect(go.Items.mock.calls.length).toBe(read);
  expect(go.DeleteSecret).not.toHaveBeenCalled();
  // Nor does anything else in the page hear of it: the field that finds a vault opens the first one at Enter.
  const heard = vi.fn();
  window.addEventListener("keydown", heard);
  fireEvent.keyDown(screen.getByRole("searchbox", { name: "Find a vault" }), { key: "Enter", code: "Enter", repeat: true });
  window.removeEventListener("keydown", heard);
  expect(heard).not.toHaveBeenCalled();
  // Once the key has come up, it is a new press.
  act(() => refresh.focus());
  enter(false);
  await waitFor(() => expect(go.Items.mock.calls.length).toBeGreaterThan(read));
  // A value of several lines still gets a line for as long as the key is down.
  const lines = document.body.appendChild(document.createElement("textarea"));
  expect(fireEvent.keyDown(lines, { key: "Enter", code: "Enter", repeat: true })).toBe(true);
  lines.remove();
});

test("spaces and line breaks at the ends of a value are pointed out", async () => {
  go.Reveal.mockResolvedValue("value of db-password\n");
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  expect(await screen.findByText(/ends with a line break/)).toBeTruthy();
});

test("text from a vault is never markup", async () => {
  const evil = `<img src=x onerror="document.title='owned'"><b>bold</b>`;
  contents["payments-prod"] = [item(Kind.Secret, "db-password", { contentType: evil, tags: { [evil]: evil } })];
  go.Reveal.mockResolvedValue(evil);
  go.Vaults.mockResolvedValue([{ id: "1", name: "payments-prod", subscription: evil, subscriptionId: "1", resourceGroup: evil, location: evil }]);
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  await waitFor(() => expect(screen.getAllByText(evil).length).toBeGreaterThanOrEqual(4));
  expect(document.querySelector("img, b")).toBeNull();
});

test("messages are never markup either, and the code has no way to make any", async () => {
  const evil = `<img src=x><b>bold</b>`;
  go.Items.mockRejectedValue(trouble(Reason.Other, { message: evil }));
  await open("payments-prod");
  expect(await screen.findByText(evil)).toBeTruthy();
  expect(document.querySelector("img, b")).toBeNull();
  const code = import.meta.glob("./**/*.{ts,tsx}", { query: "?raw", import: "default", eager: true }) as Record<string, string>;
  expect(Object.keys(code).length).toBeGreaterThan(15);
  for (const [file, text] of Object.entries(code)) {
    if (!file.includes("test")) expect(text, file).not.toMatch(/innerHTML|outerHTML|insertAdjacent|document\.write|srcdoc|\beval\b|new Function/i);
  }
});

test("keys and certificates show their public part", async () => {
  const user = await open("payments-prod", "signing");
  expect(await screen.findByDisplayValue(/BEGIN PUBLIC KEY/)).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Show value" })).toBeNull();
  await user.click(screen.getByRole("row", { name: /^pay/ }));
  expect(await screen.findByDisplayValue(/BEGIN CERTIFICATE/)).toBeTruthy();
  expect(screen.getByText("CN=Contoso CA")).toBeTruthy();
});

test("details that cannot be read say why, and the rest stays usable", async () => {
  go.Versions.mockRejectedValue(trouble(Reason.NoRole));
  contents["payments-prod"][0].expires = days(3);
  const user = await open("payments-prod", "db-password");
  expect(await screen.findByText("You don't have access to this")).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  expect(go.Copy).toHaveBeenCalled();
});

test("opening the portal", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(within(screen.getByRole("region", { name: "db-password" })).getByRole("button", { name: "Open in the Azure portal" }));
  expect(go.OpenPortal).toHaveBeenLastCalledWith("payments-prod", Kind.Secret, "db-password");
  go.OpenPortal.mockRejectedValue(trouble(Reason.Other, { message: "no browser found" }));
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: "Open in the Azure portal" }));
  expect(go.OpenPortal).toHaveBeenLastCalledWith("payments-prod", Kind.$zero, "");
  expect(await screen.findByText("No browser found")).toBeTruthy();
});

// What the user types would end up in the system's word lists and forms.
test("no field keeps or checks what is typed", async () => {
  const user = await open("payments-prod", "signing");
  await screen.findByDisplayValue(/BEGIN PUBLIC KEY/);
  await user.click(screen.getByRole("button", { name: "New secret" }));
  await user.click(screen.getByRole("button", { name: "Add a tag" }));
  const fields = [...document.querySelectorAll("input:not([type=checkbox], [type=datetime-local]), textarea")];
  expect(fields.length).toBeGreaterThanOrEqual(8);
  for (const field of fields) {
    expect(["autocomplete", "autocorrect", "autocapitalize", "spellcheck"].map((a) => field.getAttribute(a)), field.outerHTML).toEqual(["off", "off", "off", "false"]);
  }
  await user.keyboard("{Escape}");
});

// Whoever drags a selection away takes everything in it along, so also a value.
// And macOS looks up what is pressed firmly, also on the web.
test("nothing can be dragged out of the window or looked up, and dropping does nothing", async () => {
  start();
  const press = new Event("webkitmouseforcewillbegin", { bubbles: true, cancelable: true });
  for (const e of [createEvent.dragStart(document.body), createEvent.dragOver(document.body), createEvent.drop(document.body), press]) {
    fireEvent(document.body, e);
    expect(e.defaultPrevented).toBe(true);
  }
});
