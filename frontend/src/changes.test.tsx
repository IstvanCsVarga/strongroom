import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, test, vi } from "vitest";
import { Kind, Reason } from "./api";
import { cancelled, contents, days, go, item, trouble } from "./test/go";
import { later, open, start } from "./test/setup";

const rows = () => screen.queryAllByRole("row").slice(1).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());
const bar = () => within(screen.getByRole("complementary", { name: "Clipboard" })).getByRole("status").textContent;
const box = () => within(screen.getByRole("dialog"));
const text = (label: string) => (box().getByLabelText(label) as HTMLInputElement).value;
const closed = () => waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
const never = () => new Promise<never>(() => {});
const plain = { enabled: true, expires: null, notBefore: null, contentType: "", tags: {} };
const current = "2".repeat(32);
const older = "1".repeat(32);

/** local is how a date field shows a time. */
const local = (time: string) => {
  const t = new Date(time);
  return new Date(t.getTime() - t.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
};

/** create fills in what a new secret needs at least. */
const create = async (user: ReturnType<typeof start>, value = "hunter2") => {
  await user.click(await screen.findByRole("button", { name: "New secret" }));
  await user.type(box().getByLabelText("Name"), "smtp-login");
  await user.click(box().getByLabelText("Value"));
  await user.paste(value);
};

/** editable returns the button for editing once the version is known. */
const editable = async () => {
  const button = await screen.findByRole("button", { name: "Edit" });
  await waitFor(() => expect(button.getAttribute("aria-disabled")).toBe("false"));
  return button;
};
const edit = async (user: ReturnType<typeof start>) => user.click(await editable());

test("a new secret is saved as it was typed, and opened", async () => {
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(5));
  // What the user was looking for would hide it.
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "sign");
  await user.click(screen.getByRole("button", { name: "Keys 1" }));
  await create(user, " line 1\nline 2");
  expect(screen.getByRole("dialog", { name: "New secret in payments-prod" })).toBeTruthy();
  await user.type(box().getByLabelText("Content type"), "text/plain");
  await user.click(box().getByRole("checkbox", { name: "Expires" }));
  await user.tab();
  expect(document.activeElement).toBe(box().getByLabelText("Expires, date and time"));
  fireEvent.change(box().getByLabelText("Expires, date and time"), { target: { value: "2027-01-31T09:30" } });
  await user.click(box().getByRole("button", { name: "Add a tag" }));
  await user.keyboard("owner{Tab}payments");
  await user.click(box().getByRole("button", { name: "Add a tag" })); // and then nothing in it
  await user.click(box().getByRole("button", { name: "Add a tag" }));
  go.Items.mockImplementation(never);
  await user.click(box().getByRole("button", { name: "Create" }));
  expect(go.SaveSecret).toHaveBeenCalledExactlyOnceWith(
    "payments-prod", "smtp-login", " line 1\nline 2", null,
    { ...plain, expires: new Date("2027-01-31T09:30").toISOString(), contentType: "text/plain", tags: { owner: "payments" } },
  );
  await closed();
  expect(screen.getByText("smtp-login was saved").closest("[role=status]")).toBeTruthy();
  // It does not take the whole list to see it.
  expect(screen.getByRole("region", { name: "smtp-login" })).toBeTruthy();
  expect(screen.getByRole("row", { name: /^smtp-login/ }).getAttribute("aria-selected")).toBe("true");
  expect(rows()).toHaveLength(6);
});

test("a random value is filled in, hidden, and saved", async () => {
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "New secret" }));
  await user.type(box().getByLabelText("Name"), "smtp-login");
  await user.click(box().getByRole("button", { name: "Generate a random value" }));
  const made = text("Value");
  expect(made).toMatch(/^[A-Za-z0-9]{32}$/);
  expect((box().getByLabelText("Value") as HTMLInputElement).type).toBe("password");
  expect(document.activeElement).toBe(box().getByLabelText("Value"));
  expect(box().getByText(/^32 characters/)).toBeTruthy();
  expect(box().queryByRole("button", { name: /Generate/ })).toBeNull(); // it would replace what is there
  await user.click(box().getByRole("button", { name: "Create" }));
  expect(go.SaveSecret).toHaveBeenCalledExactlyOnceWith("payments-prod", "smtp-login", made, null, plain);
  await closed();
  expect(document.body.innerHTML).not.toContain(made);
});

test("a new version can have a random value, but not an edited one", async () => {
  const user = await open("payments-prod", "db-password");
  await edit(user);
  expect(box().queryByRole("button", { name: /Generate/ })).toBeNull();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await user.click(await screen.findByRole("button", { name: "New version" }));
  await user.click(box().getByRole("button", { name: "Generate a random value" }));
  expect(text("Value")).toHaveLength(32);
});

test("every new secret is announced, also one like the last", async () => {
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Secrets 3" }));
  const save = async () => {
    await create(user);
    await user.click(box().getByRole("button", { name: "Create" }));
    await closed();
    return screen.getByText("smtp-login was saved");
  };
  const first = await save();
  await later(1000);
  expect(await save()).not.toBe(first); // screen readers only read out what is new
  expect(first.isConnected).toBe(false);
  expect(screen.getByRole("button", { name: /^Secrets/ }).getAttribute("aria-pressed")).toBe("true"); // no need to leave that
});

test("the list is read again after a change", async () => {
  const user = await open("payments-prod");
  await create(user);
  contents["payments-prod"].push(item(Kind.Secret, "smtp-login"), item(Kind.Secret, "from-somebody-else"));
  await user.click(box().getByRole("button", { name: "Create" }));
  await waitFor(() => expect(rows()).toContain("from-somebody-else"));
  expect(rows().filter((name) => name === "smtp-login")).toHaveLength(1);
});

// The question is asked by the system, so the page only hears the answer.
test("who says no keeps what they have typed", async () => {
  go.SaveSecret.mockResolvedValue(null);
  const user = await open("payments-prod");
  await create(user);
  await user.click(box().getByRole("button", { name: "Create" }));
  await waitFor(() => expect(box().getByRole("button", { name: "Create" }).getAttribute("aria-disabled")).toBe("false")); // Go has said the no
  expect(text("Value")).toBe("hunter2");
  expect(box().queryByRole("alert")).toBeNull();
  go.SaveSecret.mockResolvedValue(item(Kind.Secret, "smtp-login"));
  await user.click(box().getByRole("button", { name: "Create" }));
  await closed();
  expect(go.SaveSecret).toHaveBeenCalledTimes(2);
});

test("a new secret is in view, however long the list is", async () => {
  contents["payments-prod"] = Array.from({ length: 300 }, (_, i) => item(Kind.Secret, `m${i}`));
  const user = await open("payments-prod");
  await screen.findByRole("button", { name: "All 300" });
  go.Items.mockImplementation(never);
  for (const [looking, name] of [["", "smtp-login"], ["m1", "tls-seed"]]) {
    screen.getByRole("grid").scrollTop = 0;
    if (looking) await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), looking);
    await create(user);
    await user.clear(box().getByLabelText("Name"));
    await user.type(box().getByLabelText("Name"), name);
    await user.click(box().getByRole("button", { name: "Create" }));
    await closed();
    // Rows that cannot be seen are not there.
    expect((await screen.findByRole("row", { selected: true })).textContent).toContain(name);
  }
});

// Azure gives out a few at a time, in its own order.
test("a new secret stays there while the rest of a large vault is on its way", async () => {
  contents["payments-prod"] = ["m1", "m2", "m3"].map((name) => item(Kind.Secret, name));
  const waiting: (() => void)[] = [];
  go.Items.mockImplementation(async (name, kind, next) => {
    if (kind !== Kind.Secret) return { items: [], next: "" };
    await new Promise<void>((resolve) => waiting.push(resolve));
    const at = Number(next);
    return { items: contents[name].slice(at, at + 1), next: at + 1 < contents[name].length ? String(at + 1) : "" };
  });
  const arrive = () => act(async () => waiting.pop()!());
  const user = await open("payments-prod");
  await waitFor(() => expect(waiting).toHaveLength(1));
  await arrive();
  await arrive();
  expect(rows()).toEqual(["m1", "m2"]);
  await create(user);
  contents["payments-prod"] = ["m2", "m3", "smtp-login"].map((name) => item(Kind.Secret, name)); // m1 was deleted
  await user.click(box().getByRole("button", { name: "Create" }));
  await closed();
  for (const want of [["m1", "m2", "smtp-login"], ["m1", "m2", "smtp-login"], ["m1", "m2", "m3", "smtp-login"], ["m2", "m3", "smtp-login"]]) {
    expect(rows()).toEqual(want);
    expect(screen.getByRole("region", { name: "smtp-login" })).toBeTruthy();
    if (want[0] === "m1") await arrive();
  }
});

const value = () => box().getByLabelText("Value") as HTMLInputElement;
const flip = (user: ReturnType<typeof start>) => user.click(box().getByRole("button", { name: "Show the value" }));

// Systems keep what is in there from other programs, also from those that read
// the screen to people, and keyboards do not learn it. But it cannot hold line
// breaks, which keys and certificates need.
test("a hidden secret is in a password field, also if it has line breaks", async () => {
  const user = await open("payments-prod");
  await create(user, "hunter2");
  expect(value().type).toBe("password");
  await flip(user);
  expect(value().type).toBe("text");
  await flip(user);
  await user.type(value(), "{Enter}"); // which is no part of a password
  expect(go.SaveSecret.mock.lastCall![2]).toBe("hunter2");

  await create(user, "hunter2");
  value().setSelectionRange(1, 6);
  await user.paste("1\r\n2\n");
  expect(value().type).toBe("password");
  expect(value().value).toHaveLength(6); // a dot for every character
  expect(box().getByText("6 characters in 3 lines.")).toBeTruthy(); // the dots don't tell
  expect(document.activeElement).toBe(value());
  expect(value().selectionStart).toBe(5); // after what was pasted
  await user.keyboard("{Backspace}"); // a line break
  await flip(user);
  expect(value().type).toBe("textarea");
  expect(value().value).toBe("h1\n22");
  value().focus();
  value().setSelectionRange(4, 4);
  await user.keyboard("{Backspace}{Backspace}"); // no line break is left
  expect(document.activeElement).toBe(value());
  expect(value().value).toBe("h12");
  await user.paste("{\n}");
  await flip(user);
  expect(value().type).toBe("password");
  await user.click(box().getByRole("button", { name: "Create" }));
  expect(go.SaveSecret.mock.lastCall![2]).toBe("h1{\n}2");

  // The browser must not insert it once more.
  await create(user, "");
  expect(insert("one line")).toBe(true);
  expect(insert(null, "insertLineBreak")).toBe(true);
  expect(insert("two\nlines")).toBe(false);
  await flip(user);
  expect(value().value).toBe("two\nlines");
  value().setSelectionRange(0, 3);
  expect(insert("1\r\n2")).toBe(true); // a larger field can do that by itself
  expect(value().value).toBe("two\nlines");
});

/** insert returns whether the browser may do that itself. */
const insert = (data: string | null, inputType = "insertFromPaste") => fireEvent(value(), new InputEvent("beforeinput", { data, inputType, bubbles: true, cancelable: true }));

// On Linux the middle button inserts what is selected somewhere. The browser
// tells about that as if it was pasted, and gives what is on the clipboard.
test.each(["insertFromPaste", "insertFromDrop"])("what gets into the field is what the browser is about to insert: %s", async (how) => {
  const user = await open("payments-prod");
  await create(user, "");
  expect(fireEvent.paste(value(), { clipboardData: { getData: () => "Dear Bob,\nthis is private" } })).toBe(true);
  expect(value().value).toBe("");
  expect(insert("-----BEGIN KEY-----\r\nabc\rdef\n", how)).toBe(false);
  await user.click(box().getByRole("button", { name: "Create" }));
  expect(go.SaveSecret.mock.lastCall![2]).toBe("-----BEGIN KEY-----\nabc\ndef\n");
});

test.each(["hunter2", "hunter\n2"])("a typed secret is hidden, and the browser never copies it: %j", async (typed) => {
  const user = await open("payments-prod");
  await create(user, typed);
  const hidden = () => value().type === "password" && box().getByRole("button", { name: "Show the value" }).getAttribute("aria-pressed") === "false";
  const refuses = () => {
    expect(fireEvent.copy(value())).toBe(false);
    expect(fireEvent.cut(value())).toBe(false);
    expect(fireEvent.contextMenu(value())).toBe(false); // macOS would offer to search the web for it
  };
  expect(hidden()).toBe(true);
  refuses();
  await flip(user);
  expect(hidden()).toBe(false);
  refuses();
  expect(go.Copy).not.toHaveBeenCalled();

  // It stays as long as somebody types.
  await later(29_000);
  await user.type(value(), "!");
  value().setSelectionRange(2, 4);
  await later(29_000);
  expect(hidden()).toBe(false);
  await later(1_100);
  expect(hidden()).toBe(true);
  // Nobody loses their place.
  expect(document.activeElement).toBe(value());
  expect([value().selectionStart, value().selectionEnd]).toEqual([2, 4]);
  await flip(user);
  expect(value().value).toBe(`${typed}!`);
  expect(document.activeElement).not.toBe(value()); // they may be about to press that button again
  vi.spyOn(document, "hidden", "get").mockReturnValue(true);
  act(() => void document.dispatchEvent(new Event("visibilitychange")));
  expect(hidden()).toBe(true);
  vi.restoreAllMocks();
});

test("what cannot be saved is not sent to Azure", async () => {
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "New secret" }));
  const tries = async () => {
    await user.click(box().getByRole("button", { name: "Create" }));
    return [...screen.getByRole("dialog").querySelectorAll("input:invalid, textarea:invalid")].map((e) => (e as HTMLInputElement).labels?.[0]?.textContent || e.getAttribute("aria-label"));
  };
  expect(await tries()).toEqual(["Name", "Value"]);
  await user.type(box().getByLabelText("Name"), "smtp_login");
  await user.type(box().getByLabelText("Value"), "x");
  expect(await tries()).toEqual(["Name"]);
  await user.clear(box().getByLabelText("Name"));
  await user.type(box().getByLabelText("Name"), "smtp-login");
  await user.click(box().getByLabelText("Value"));
  await user.paste("\n" + "é".repeat(12_800)); // two bytes each
  expect(await tries()).toEqual(["Value"]);
  await flip(user); // which is another field
  expect(await tries()).toEqual(["Value"]);
  await user.type(box().getByLabelText("Value"), "{Backspace}");
  await user.click(box().getByRole("checkbox", { name: "Expires" }));
  expect(await tries()).toEqual(["Expires, date and time"]);
  await user.click(box().getByRole("checkbox", { name: "Expires" }));
  await user.click(box().getByRole("button", { name: "Add a tag" }));
  await user.type(box().getByLabelText("Value of tag 1"), "payments");
  expect(await tries()).toEqual(["Name of tag 1"]);
  await user.type(box().getByLabelText("Name of tag 1"), "owner");
  await user.click(box().getByRole("button", { name: "Add a tag" }));
  await user.keyboard("owner");
  expect(await tries()).toEqual(["Name of tag 2"]);
  expect(go.SaveSecret).not.toHaveBeenCalled();
  await user.type(box().getByLabelText("Name of tag 2"), "2");
  await user.click(box().getByRole("button", { name: "Create" }));
  expect(go.SaveSecret.mock.calls[0][4].tags).toEqual({ owner: "payments", owner2: "" });
});

test("spaces and line breaks at the ends of a new value are pointed out, and go if the user says so", async () => {
  const user = await open("payments-prod");
  await create(user, "\thunter2\n");
  const hint = box().getByText(/^9 characters. The value begins with a space and ends with a line break/);
  expect(box().getByLabelText("Value").getAttribute("aria-describedby")).toBe(hint.id);
  await user.click(box().getByRole("button", { name: "Remove" }));
  expect(text("Value")).toBe("hunter2");
  expect(document.activeElement).toBe(box().getByLabelText("Value"));
  expect(box().queryByText(/ends with/)).toBeNull();
});

test("Azure takes fifteen tags", async () => {
  const user = await open("payments-prod");
  await create(user);
  const add = box().getByRole("button", { name: "Add a tag" });
  for (let i = 0; i < 20; i++) fireEvent.click(add);
  expect(box().getAllByPlaceholderText("Name")).toHaveLength(15);
  expect(add.getAttribute("aria-disabled")).toBe("true");
  await user.click(box().getByRole("button", { name: "Remove tag 15" }));
  expect(add.getAttribute("aria-disabled")).toBe("false");
});

test("a refused change says what it takes", async () => {
  const user = await open("payments-prod");
  await create(user);
  for (const [reason, what] of [
    [Reason.NoRole, /Key Vault Secrets Officer/],
    [Reason.NoPolicy, /permission Set/],
    [Reason.Exists, /another name/],
    // Nobody knows how far it got.
    [Reason.Unsure, /may have been saved/],
    // That was before anything could be saved.
    [Reason.Unreachable, /^No answer from payments-prod/],
  ] as const) {
    go.SaveSecret.mockRejectedValueOnce(trouble(reason));
    await user.click(box().getByRole("button", { name: "Create" }));
    expect((await box().findByRole("alert")).textContent).toMatch(what);
  }
  expect(text("Value")).toBe("hunter2");
  go.SaveSecret.mockImplementation(never);
  await user.click(box().getByRole("button", { name: "Create" }));
  expect(box().queryByRole("alert")).toBeNull(); // that was about the last try
});

// Go begins what it says with a small letter, or with the name of the secret, which is spelled as it is.
test("what Go says about a secret that was not saved begins with its name as it is spelled", async () => {
  const user = await open("payments-prod", "db-password");
  await edit(user);
  await user.clear(box().getByLabelText("Content type"));
  await user.type(box().getByLabelText("Content type"), "text/html");
  go.SaveProperties.mockRejectedValueOnce(trouble(Reason.Other, { message: "db-password has changed meanwhile, so nothing was saved. Look at it once more" }));
  await user.click(box().getByRole("button", { name: "Save" }));
  expect((await box().findByRole("alert")).textContent).toBe("That did not workdb-password has changed meanwhile, so nothing was saved. Look at it once more");
});

// The dialog can be longer than the window. Who has pressed the button at its
// end would not notice a message at its start.
test("a refused change says so next to the button, and in view", async () => {
  const seen: Element[] = [];
  const scroll = vi.spyOn(Element.prototype, "scrollIntoView").mockImplementation(function (this: Element) {
    seen.push(this);
  });
  const user = await open("payments-prod");
  await create(user);
  for (let i = 0; i < 2; i++) {
    seen.length = 0;
    go.SaveSecret.mockRejectedValueOnce(trouble(Reason.NoRole));
    await user.click(box().getByRole("button", { name: "Create" }));
    const alert = await box().findByRole("alert");
    expect(seen).toHaveLength(1);
    expect(seen[0].contains(alert)).toBe(true);
    expect(scroll).toHaveBeenLastCalledWith({ block: "nearest" });
    const after = (a: Element, b: Element) => !!(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
    expect([after(box().getByRole("button", { name: "Add a tag" }), alert), after(alert, box().getByRole("button", { name: "Cancel" }))]).toEqual([true, true]);
    await user.type(box().getByLabelText("Content type"), "x");
    expect(seen).toHaveLength(1); // nobody is pulled away from what they are doing
  }
  scroll.mockRestore();
});

test("giving up while it is being saved", async () => {
  go.SaveSecret.mockImplementation(never);
  const user = await open("payments-prod");
  await create(user);
  await user.click(box().getByRole("button", { name: "Create" }));
  await user.keyboard("{Enter}");
  expect(go.SaveSecret).toHaveBeenCalledOnce(); // once is enough
  expect(box().getByRole("status").textContent).toBe("Saving…");
  const read = go.Items.mock.calls.length;
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await closed();
  expect(cancelled).toContain("SaveSecret");
  await waitFor(() => expect(go.Items.mock.calls.length).toBeGreaterThan(read)); // it may have been too late
  expect(screen.queryByRole("alert")).toBeNull();
});

test("nothing can be changed while it is being saved", async () => {
  let answer!: (secret: null) => void;
  go.SaveSecret.mockImplementation(() => new Promise((resolve) => (answer = resolve)));
  const user = await open("payments-prod");
  await create(user);
  await user.keyboard("{Enter}");
  expect(document.activeElement).toBe(box().getByRole("button", { name: "Create" })); // the keyboard does not get lost
  for (const label of ["Name", "Value", "Content type"]) await user.type(box().getByLabelText(label), "-and-the-rest");
  await user.click(box().getByRole("checkbox", { name: "Enabled" }));
  await user.click(box().getByRole("button", { name: "Add a tag" }));
  expect([text("Name"), text("Value"), text("Content type")]).toEqual(["smtp-login", "hunter2", ""]);
  expect(box().getByRole<HTMLInputElement>("checkbox", { name: "Enabled" }).checked).toBe(true);
  expect(box().queryByPlaceholderText("Name")).toBeNull();
  await act(async () => answer(null)); // the user has said no
  await user.type(value(), "!");
  expect(text("Value")).toBe("hunter2!");
});

// Nobody knows what has become of it, so the window has to look.
test("a save without an answer has the vault read again", async () => {
  go.SaveSecret.mockRejectedValue(trouble(Reason.Unsure));
  const user = await open("payments-prod");
  const search = screen.getByRole<HTMLInputElement>("searchbox", { name: "Find in payments-prod" });
  await user.type(search, "sign");
  await create(user);
  await user.click(box().getByRole("button", { name: "Create" }));
  await box().findByRole("alert");
  const read = go.Items.mock.calls.length;
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await waitFor(() => expect(go.Items.mock.calls.length).toBeGreaterThan(read));
  expect(search.value).toBe("sign");
});

// A proxy may have passed the change on and kept Azure's answer. The network is
// what they can do something about then.
test("a save that something else has answered says who it was", async () => {
  go.SaveSecret.mockRejectedValueOnce(trouble(Reason.Unsure, { intercepted: true }));
  const user = await open("payments-prod");
  await create(user);
  await user.click(box().getByRole("button", { name: "Create" }));
  expect((await box().findByRole("alert")).textContent).toMatch(/Something on your network answered instead of Azure\. The secret may have been saved\./);
  go.SaveSecret.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(box().getByRole("button", { name: "Create" }));
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/^It is not clear whether that worked\s*The secret may have been saved\./));
});

// What comes back without a word of Go's, such as a crash in Go, is no answer of Go's: nobody knows how far the save has come.
test("a save that ends without a word of Go's is one without a clear answer", async () => {
  go.SaveSecret.mockRejectedValueOnce(new Error("runtime error: index out of range"));
  const user = await open("payments-prod");
  await create(user);
  await user.click(box().getByRole("button", { name: "Create" }));
  expect((await box().findByRole("alert")).textContent).toMatch(/^It is not clear whether that worked\s*The secret may have been saved\./);
});

test("having to sign in again does not lose what was typed", async () => {
  go.SaveSecret.mockRejectedValueOnce(trouble(Reason.SignIn, { signIn: "again" }));
  const user = await open("payments-prod");
  await create(user);
  await user.click(box().getByRole("button", { name: "Create" }));
  await user.click(await box().findByRole("button", { name: "Sign in" }));
  expect(go.SignIn).toHaveBeenCalledOnce();
  await waitFor(() => expect(box().queryByRole("alert")).toBeNull()); // that is solved
  expect(go.SaveSecret).toHaveBeenCalledOnce(); // and nothing more was asked for
  expect(text("Value")).toBe("hunter2");
  await user.click(box().getByRole("button", { name: "Create" }));
  await closed();
});

// Signing in again has the vault read again, and that can go wrong as well.
test.each([
  ["cannot be read", () => go.Items.mockRejectedValue(trouble(Reason.Throttled))],
  ["does not have the secret any more", () => void contents["payments-prod"].splice(0, 1)],
])("what was typed is not lost if the vault %s by then", async (_, change) => {
  go.SaveSecret.mockRejectedValueOnce(trouble(Reason.SignIn, { signIn: "again" }));
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "New version" }));
  await user.type(value(), "hunter3");
  await user.click(box().getByRole("button", { name: "Save" }));
  change();
  await user.click(await box().findByRole("button", { name: "Sign in" }));
  await waitFor(() => expect(screen.queryByRole("region", { name: "db-password" })).toBeNull());
  expect(value().value).toBe("hunter3");
  await user.click(box().getByRole("button", { name: "Save" }));
  await closed();
  expect(go.SaveSecret.mock.lastCall!.slice(0, 3)).toEqual(["payments-prod", "db-password", "hunter3"]);
});

test("new secrets have a shortcut, where there is something to add to", async () => {
  const user = await open("sandbox");
  await screen.findByText("This vault is empty");
  await user.keyboard("{Control>}n{/Control}");
  expect(screen.getByRole("dialog", { name: "New secret in sandbox" })).toBeTruthy();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await user.click(screen.getByRole("button", { name: "web-prod" }));
  await screen.findByText(/none of yours/);
  expect(screen.queryByRole("button", { name: "New secret" })).toBeNull();
  await user.keyboard("{Control>}n{/Control}");
  expect(screen.queryByRole("dialog")).toBeNull();
});

test("a new version takes over what describes the secret, but not its dates", async () => {
  const newest = item(Kind.Secret, "db-password", { enabled: false, contentType: "text/plain", expires: days(9), notBefore: days(-9), tags: { owner: "payments" } });
  contents["payments-prod"][0] = newest;
  go.Versions.mockResolvedValue([
    { ...newest, version: current },
    { ...newest, version: older, contentType: "text/html", tags: {} },
  ]);
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByTitle(older));
  await user.click(screen.getByRole("button", { name: "New version" }));
  expect(screen.getByRole("dialog", { name: "New version of db-password" })).toBeTruthy();
  expect(box().queryByLabelText("Name")).toBeNull();
  expect(box().queryByText(/older version/)).toBeNull();
  expect(box().getByText(/The current version expires on/)).toBeTruthy();
  await user.type(box().getByLabelText("Value"), "hunter3");
  go.Items.mockImplementation(never);
  await user.click(box().getByRole("button", { name: "Save" }));
  // Others may change the rest meanwhile, so Go has to know what is the user's doing.
  const saw = { enabled: false, expires: newest.expires, notBefore: newest.notBefore, contentType: "text/plain", tags: { owner: "payments" } };
  expect(go.SaveSecret).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password", "hunter3", saw, { ...plain, contentType: "text/plain", tags: { owner: "payments" } });
  await closed();
  // The older version that was open makes way for it.
  expect(screen.getByText("https://payments-prod.vault.azure.net/secrets/db-password")).toBeTruthy();
  expect(screen.queryByText("Disabled. Expires in 9 days")).toBeNull();
});

test("giving up on a new version goes back to what was open", async () => {
  contents["payments-prod"][0] = item(Kind.Secret, "db-password", { expires: days(-9) });
  go.SaveSecret.mockRejectedValue(trouble(Reason.NoRole));
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByTitle(older));
  await user.click(screen.getByRole("button", { name: "New version" }));
  expect(box().getByText(/The current version expired on/)).toBeTruthy();
  await user.type(box().getByLabelText("Value"), "x");
  await user.click(box().getByRole("button", { name: "Save" }));
  await box().findByRole("alert");
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.getByTitle(older).getAttribute("aria-pressed")).toBe("true");
});

test("a shown value is gone once there is a newer one", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByRole("button", { name: "Show value" }));
  expect(await screen.findByText("value of db-password")).toBeTruthy();
  await user.click(screen.getByRole("button", { name: "New version" }));
  await user.type(box().getByLabelText("Value"), "x");
  go.Versions.mockImplementation(never);
  await user.click(box().getByRole("button", { name: "Save" }));
  await closed();
  expect(screen.queryByText("value of db-password")).toBeNull();
});

test("editing sends what was there and what is to be there", async () => {
  // Azure knows seconds. Date fields don't show them, and must not lose them.
  const was = { enabled: true, expires: "2026-09-01T10:20:33Z", notBefore: "2026-01-02T03:04:05Z", contentType: "text/plain", tags: { owner: "payments", team: "a" } };
  contents["payments-prod"][0] = item(Kind.Secret, "db-password", was);
  const user = await open("payments-prod", "db-password");
  await edit(user);
  expect(screen.getByRole("dialog", { name: "Edit db-password" })).toBeTruthy();
  expect(box().queryByLabelText("Value")).toBeNull();
  expect(text("Expires, date and time")).toBe(local(was.expires));
  expect(box().queryByText(/current version/)).toBeNull();
  await user.clear(box().getByLabelText("Content type"));
  await user.type(box().getByLabelText("Content type"), "text/html");
  await user.click(box().getByRole("checkbox", { name: "Valid from" }));
  await user.click(box().getByRole("button", { name: "Remove tag team" }));
  expect(screen.getByRole("dialog").contains(document.activeElement)).toBe(true); // although the button is gone
  go.Items.mockImplementation(never);
  go.Versions.mockImplementation(never);
  await user.click(box().getByRole("button", { name: "Save" }));
  expect(go.SaveProperties).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password", current, was, { ...was, notBefore: null, contentType: "text/html", tags: { owner: "payments" } });
  await closed();
  expect(screen.getByText("text/html")).toBeTruthy();
  expect(within(screen.getByRole("region", { name: "db-password" })).queryByText("Valid from")).toBeNull();
  // Once more, from what is there by now.
  await user.click(screen.getByRole("button", { name: "Edit" }));
  await user.click(box().getByRole("checkbox", { name: "Enabled" }));
  await user.click(box().getByRole("button", { name: "Save" }));
  const [, , version, from, to] = go.SaveProperties.mock.lastCall!;
  expect([version, from.contentType, from.enabled, to.enabled]).toEqual([current, "text/html", true, false]);
  await waitFor(() => expect(within(screen.getByRole("row", { name: /^db-password/ })).getByText("Disabled")).toBeTruthy());
});

// Go only changes what differs between what the user saw and what they want.
// "Never" is often written as the last second that fits into a date.
test.each([
  ["9999-12-31T23:59:59Z", "1970-01-01T00:00:00Z"],
  ["9999-12-31T00:00:00Z", "1970-01-01T23:59:59Z"],
])("dates that no field can show are kept, and in nobody's way: %s", async (expires, notBefore) => {
  const was = { enabled: false, expires, notBefore, contentType: "", tags: {} };
  contents["payments-prod"][0] = item(Kind.Secret, "db-password", was);
  const user = await open("payments-prod", "db-password");
  await edit(user);
  await user.type(box().getByLabelText("Content type"), "text/html");
  await user.click(box().getByRole("button", { name: "Save" }));
  expect(go.SaveProperties).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password", current, was, { ...was, contentType: "text/html" });
});

test("what others change meanwhile is not undone", async () => {
  const user = await open("payments-prod", "db-password");
  await editable();
  let arrive!: () => void;
  const late = new Promise<void>((resolve) => (arrive = resolve));
  go.Versions.mockImplementation(async (_, kind, name) => {
    await late;
    return [item(kind, name, { version: "9".repeat(32), contentType: "text/html", updated: days(0) })];
  });
  await user.keyboard("{F5}");
  await later(1000);
  await user.click(screen.getByRole("button", { name: "Edit" }));
  await act(async () => arrive());
  await screen.findByTitle("9".repeat(32));
  await user.click(box().getByRole("checkbox", { name: "Enabled" }));
  await user.click(box().getByRole("button", { name: "Save" }));
  const [, , version, from, to] = go.SaveProperties.mock.lastCall!;
  expect([version, from.contentType, to.contentType]).toEqual([current, "", ""]);
});

// People work their way down what a search has found. Azure finds by tags and
// content types as well, which is what they change.
test("a search does not hide what was just saved", async () => {
  const tagged = (name: string) => item(Kind.Secret, name, { contentType: "text/plain", tags: { team: "payments" } });
  contents["payments-prod"] = [tagged("a"), tagged("b"), tagged("c"), item(Kind.Secret, "d")];
  go.FindItems.mockImplementation(async (name, query) =>
    contents[name].filter((i) => [i.name, i.contentType, ...Object.entries(i.tags ?? {}).flat()].some((text) => text!.includes(query))).map((i) => `${i.kind}/${i.name}`),
  );
  const change = (name: string, to: object) => {
    const at = contents["payments-prod"].findIndex((i) => i.name === name);
    return (contents["payments-prod"][at] = { ...contents["payments-prod"][at], ...to, updated: days(0) });
  };
  go.SaveProperties.mockImplementation(async (_, name, version, _from, to) => ({ ...change(name, to), version }));
  const user = await open("payments-prod");
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "payments");
  await waitFor(() => expect(rows()).toEqual(["a", "b", "c"]));
  const untag = async (name: string) => {
    await user.click(screen.getByRole("row", { name: new RegExp(`^${name}\\b`) }));
    await edit(user);
    await user.click(box().getByRole("button", { name: "Remove tag team" }));
    await user.click(box().getByRole("button", { name: "Save" }));
  };
  await untag("a");
  await closed();
  await later(1000);
  expect(rows()).toEqual(["a", "b", "c"]);
  expect(screen.getByRole("region", { name: "a" })).toBeTruthy();
  // Azure can have saved it without saying so.
  go.SaveProperties.mockImplementation(async (_, name, _version, _from, to) => {
    change(name, to);
    throw trouble(Reason.Unsure);
  });
  await untag("b");
  await box().findByRole("alert");
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await later(1000);
  expect(screen.getByRole("region", { name: "b" })).toBeTruthy();
  expect(rows()).toEqual(["a", "b", "c"]);
  // That lasts until the next search.
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "{Backspace}");
  await waitFor(() => expect(rows()).toEqual(["c"]));
  await untag("c");
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await later(1000);
  expect(rows()).toEqual(["c"]);
  await user.click(screen.getByRole("button", { name: "Match case" }));
  expect(await screen.findByText("No match")).toBeTruthy();
});

// Lists of versions come later than what has just been saved.
test("the version before a new one is not taken for the current one", async () => {
  const user = await open("payments-prod", "db-password");
  expect((await screen.findByTitle(current)).textContent).toMatch(/Current/);
  let arrive!: () => void;
  const late = new Promise<void>((resolve) => (arrive = resolve));
  go.Versions.mockImplementation(async (_, kind, name) => {
    await late;
    return [item(kind, name, { version: "3".repeat(32), created: days(0), updated: days(0) }), item(kind, name, { version: current }), item(kind, name, { version: older, created: days(-400) })];
  });
  go.SaveSecret.mockImplementation(async (vault, name, _value, _from, to) => {
    contents[vault][0] = item(Kind.Secret, name, { ...to, created: days(0), updated: days(0) });
    return { ...contents[vault][0], version: "3".repeat(32) };
  });
  await user.click(screen.getByRole("button", { name: "New version" }));
  await user.type(value(), "hunter3");
  await user.click(box().getByRole("button", { name: "Save" }));
  await closed();
  await later(1000);
  const before = screen.getByTitle(current);
  expect(before.textContent).not.toMatch(/Current/);
  expect(before.getAttribute("aria-pressed")).toBe("false");
  await user.click(before);
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  expect(go.Copy).toHaveBeenCalledExactlyOnceWith("payments-prod", "db-password", current, "");
  await waitFor(() => expect(bar()).toMatch(/only an older version/));
  await user.click(screen.getByRole("button", { name: "Edit" }));
  expect(box().getByText(/older version/)).toBeTruthy();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await act(async () => arrive());
  expect((await screen.findByTitle("3".repeat(32))).textContent).toMatch(/Current/);
  expect(screen.getByTitle(current).getAttribute("aria-pressed")).toBe("true"); // the user is still looking at that one
});

test.each([
  ["the current version", current, false],
  ["an older version", older, true],
])("%s stays what it is if Azure does not tell about the others any more", async (_, version, isOlder) => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByTitle(version));
  go.Versions.mockRejectedValue(trouble(Reason.Unreachable));
  await user.keyboard("{F5}");
  await screen.findByRole("alert");
  expect(screen.queryByTitle(version)).toBeNull();
  await user.click(screen.getByRole("button", { name: "Copy value" }));
  await waitFor(() => expect(bar()).not.toBe(""));
  expect(/only an older version/.test(bar()!)).toBe(isOlder);
  await user.click(screen.getByRole("button", { name: "Edit" }));
  expect(!!box().queryByText(/older version/)).toBe(isOlder);
});

test("editing an older version leaves the current one alone", async () => {
  const user = await open("payments-prod", "db-password");
  await user.click(await screen.findByTitle(older));
  await user.click(screen.getByRole("button", { name: "Edit" }));
  expect(box().getByText(/older version/)).toBeTruthy();
  await user.click(box().getByRole("checkbox", { name: "Enabled" }));
  go.Items.mockImplementation(never);
  await user.click(box().getByRole("button", { name: "Save" }));
  expect(go.SaveProperties.mock.lastCall![2]).toBe(older);
  await closed();
  expect(screen.getByTitle(older).getAttribute("aria-pressed")).toBe("true");
  expect(screen.getByText("db-password was saved")).toBeTruthy();
  expect(within(screen.getByRole("row", { name: /^db-password/ })).queryByText("Disabled")).toBeNull();
});

// Azure changes versions, and the list of a vault does not name them.
test("nothing can be edited before its version is known", async () => {
  go.Versions.mockRejectedValue(trouble(Reason.NoRole));
  const user = await open("payments-prod", "db-password");
  await screen.findByRole("alert");
  const button = screen.getByRole("button", { name: "Edit" });
  expect(button.getAttribute("aria-disabled")).toBe("true");
  await user.click(button);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.getByRole("button", { name: "New version" })).toBeTruthy();
});

// The browser gives the keyboard back to the button, if that is still there.
test("the button for editing stays where it is after a change", async () => {
  const user = await open("payments-prod", "db-password");
  const button = await editable();
  await user.click(button);
  await user.type(box().getByLabelText("Content type"), "text/plain");
  contents["payments-prod"][0] = item(Kind.Secret, "db-password", { contentType: "text/plain", updated: days(0) });
  let arrive!: () => void;
  const late = new Promise<void>((resolve) => (arrive = resolve));
  go.Versions.mockImplementation(async (_, kind, name) => {
    await late;
    return [item(kind, name, { version: current, contentType: "text/plain", updated: days(0) })];
  });
  await user.click(box().getByRole("button", { name: "Save" }));
  await closed();
  await later(1000);
  expect([button.isConnected, button.getAttribute("aria-disabled")]).toEqual([true, "true"]);
  await act(async () => arrive());
  expect([button.isConnected, button.getAttribute("aria-disabled")]).toEqual([true, "false"]);
});

// A key gets a version like its current one, which Go asks about. There is nothing to type for it.
test("only secrets that people look after can be edited, and only they and keys get a new version", async () => {
  contents["payments-prod"].push(item(Kind.Secret, "left-behind", { managed: true }));
  const user = await open("payments-prod");
  for (const name of ["signing", "pay", "left-behind"]) {
    await user.click(await screen.findByRole("row", { name: new RegExp(`^${name}`) }));
    await screen.findByTitle(current);
    expect(screen.queryByRole("button", { name: "Edit" })).toBeNull();
    expect(screen.queryAllByRole("button", { name: "New version" }), name).toHaveLength(name === "signing" ? 1 : 0);
  }
  await user.click(await screen.findByRole("row", { name: /^signing/ }));
  await user.click(screen.getByRole("button", { name: "New version" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

test("people who manage a vault can give themselves access, and it opens by itself", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  const user = await open("payments-prod");
  go.GrantAccess.mockResolvedValueOnce(false);
  await user.click(await screen.findByRole("button", { name: "Give yourself access" }));
  expect(screen.queryByText(/You have the roles now/)).toBeNull(); // they have said no
  const told = screen.getAllByRole("status"); // screen readers only read out what changes in these
  const before = go.Items.mock.calls.length;
  await user.click(screen.getByRole("button", { name: "Give yourself access" }));
  expect(go.GrantAccess).toHaveBeenLastCalledWith("payments-prod");
  expect(await screen.findByText(/You have the roles now/)).toBeTruthy();
  expect(go.Items.mock.calls.length).toBeGreaterThan(before); // it may work at once
  const heard = () => told.map((e) => e.textContent).join(" ");
  expect(heard()).toMatch(/Waiting for Azure to let you in/);
  for (let i = 0; i < 3; i++) {
    const tries = go.Items.mock.calls.length;
    await later(10_100);
    expect(go.Items.mock.calls.length).toBeGreaterThan(tries);
    expect(screen.getByText(/You have the roles now/)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  }
  // One answer can come long before another.
  go.Items.mockImplementation(async (_, kind) => {
    if (kind !== Kind.Secret) await new Promise((resolve) => setTimeout(resolve, 15_000));
    throw trouble(Reason.NoRole);
  });
  const tries = go.Items.mock.calls.length;
  await later(10_100);
  await later(1_000);
  expect(screen.getByText(/You have the roles now/)).toBeTruthy();
  expect(screen.queryByText(/missing/)).toBeNull();
  await later(11_000); // longer than between two looks, but nobody gives up on an answer
  expect(go.Items.mock.calls.length).toBe(tries + 3);

  const opens = () => go.Items.mockImplementation(async (name, kind) => ({ items: contents[name].filter((i) => i.kind === kind), next: "" }));
  opens();
  await later(5_000); // for the last of those answers
  expect(heard()).not.toMatch(/is open/);
  await later(10_100);
  expect(rows()).toHaveLength(5);
  expect(heard()).toMatch(/payments-prod is open now/);
  expect(heard()).not.toMatch(/Waiting/);
  const all = go.Items.mock.calls.length;
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(all);

  // Not all of Azure hears of the roles at the same time.
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await user.keyboard("{F5}");
  expect(await screen.findByText(/You have the roles now/)).toBeTruthy();
  opens();
  await later(10_100);
  expect(rows()).toHaveLength(5);
});

// Each of the two roles starts to work by itself.
test("a vault can open in parts", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Give yourself access" }));
  await screen.findByText(/You have the roles now/);
  const answer = (...kinds: Kind[]) =>
    go.Items.mockImplementation(async (name, kind) => {
      if (!kinds.includes(kind)) throw trouble(Reason.NoRole);
      return { items: contents[name].filter((i) => i.kind === kind), next: "" };
    });
  answer(Kind.Secret);
  await later(10_100);
  expect(rows()).toHaveLength(3);
  const told = screen.getByText(/Keys and certificates are still missing/);
  expect(told.closest("[role=status]")!.textContent).not.toMatch(/don't have access|is open/);
  expect(screen.getByRole("button", { name: "All 3…" })).toBeTruthy();
  expect(screen.getByRole("button", { name: "Keys …" })).toBeTruthy();
  expect(screen.getByRole("button", { name: "Secrets 3" })).toBeTruthy();
  // Looking again does not have screen readers say it again and again.
  const tries = go.Items.mock.calls.length;
  await later(10_100);
  expect(go.Items.mock.calls.length).toBeGreaterThan(tries);
  expect(told.isConnected).toBe(true);
  // It also goes on while the user looks at what is there.
  await user.click(screen.getByRole("button", { name: /^Secrets/ }));
  expect(screen.queryByText(/still missing/)).toBeNull();
  answer(Kind.Secret, Kind.Key, Kind.Certificate);
  await later(10_100);
  expect(screen.getByRole("button", { name: "Keys 1" })).toBeTruthy();
  expect(screen.getByText("payments-prod is open now")).toBeTruthy();
});

test("a look that Azure does not answer does not end the wait for access", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Give yourself access" }));
  await screen.findByText(/You have the roles now/);
  go.Items.mockRejectedValue(trouble(Reason.Unreachable)); // a moment without a network
  await later(10_100);
  expect(screen.getByText(/You have the roles now/)).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
  go.Items.mockImplementation(async (name, kind) => ({ items: contents[name].filter((i) => i.kind === kind), next: "" }));
  await later(10_100);
  expect(rows()).toHaveLength(5);
});

// A look only asks whether Azure answers otherwise by now. Until it does, nothing that is shown changes.
test("a look at a vault that waits leaves alone what is open", async () => {
  contents["payments-prod"] = contents["payments-prod"].filter((i) => i.kind !== Kind.Key);
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Give yourself access" }));
  await screen.findByText(/You have the roles now/);
  // The keys open, and there are none. The certificate comes on a second page. The secrets take longer, and each
  // answer takes a moment.
  go.Items.mockImplementation(async (name, kind, next) => {
    await new Promise((resolve) => setTimeout(resolve, 300));
    if (kind === Kind.Secret) throw trouble(Reason.NoRole);
    if (kind === Kind.Certificate && !next) return { items: [], next: "more" };
    return { items: contents[name].filter((i) => i.kind === kind), next: "" };
  });
  await later(10_100);
  for (let i = 0; i < 2; i++) await later(400);
  const status = () => screen.getByRole("tabpanel", { name: "payments-prod" }).querySelector("[role=status]")!.textContent;
  const said = "Secrets are still missing. They come by themselves, as soon as Azure lets you see them.";
  const same = () => {
    expect(status()).toBe(said);
    expect(rows()).toEqual(["pay"]);
    expect(screen.getByRole("button", { name: "Keys 0" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Certificates 1" })).toBeTruthy();
  };
  same();
  const tries = go.Items.mock.calls.length;
  await later(10_100); // in the middle of the next look
  expect(go.Items.mock.calls.length).toBe(tries + 3);
  same();
  await later(400); // between the two pages of the certificates
  expect(go.Items.mock.calls.length).toBe(tries + 4);
  same();
  await later(400);
  same();
  await user.click(screen.getByRole("button", { name: /^Keys/ }));
  expect(screen.getByRole("heading", { name: "No keys in this vault" })).toBeTruthy();
  await later(10_100); // in the middle of the one after that
  expect(go.Items.mock.calls.length).toBe(tries + 7);
  expect(screen.getByRole("heading", { name: "No keys in this vault" })).toBeTruthy();
  expect(screen.queryByText(/Waiting for Azure to let you in/)).toBeNull();
  expect(document.querySelector(".skeleton")).toBeNull();
});

test("a look that Azure does not answer leaves a list that is open as it is, and a refusal takes it away", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Give yourself access" }));
  await screen.findByText(/You have the roles now/);
  const keeps = (reasons: Partial<Record<Kind, Reason>>) =>
    go.Items.mockImplementation(async (name, kind) => {
      const why = reasons[kind];
      if (why) throw trouble(why, why === Reason.Firewall ? { address: "203.0.113.7", public: true } : {});
      return { items: contents[name].filter((i) => i.kind === kind), next: "" };
    });
  keeps({ [Kind.Key]: Reason.NoRole });
  await later(10_100);
  expect(rows()).toHaveLength(4);
  await user.click(screen.getByRole("row", { name: /^api-token\b/ }));
  await user.keyboard("{Control>}");
  await user.click(screen.getByRole("row", { name: /^db-password\b/ }));
  await user.keyboard("{/Control}");
  const status = () => screen.getByRole("tabpanel", { name: "payments-prod" }).querySelector("[role=status]")!.textContent;
  expect(status()).toMatch(/2 selected/);
  for (const reason of [Reason.Throttled, Reason.Unreachable, Reason.Intercepted]) {
    keeps({ [Kind.Key]: Reason.NoRole, [Kind.Secret]: reason });
    await later(10_100);
    expect(rows()).toHaveLength(4);
    expect(status()).toBe("2 selectedKeys are still missing. They come by themselves, as soon as Azure lets you see them.");
  }
  // Azure's no is an answer: nobody is shown what they may not see any more.
  keeps({ [Kind.Key]: Reason.NoRole, [Kind.Secret]: Reason.Firewall });
  await later(10_100);
  expect(rows()).toEqual(["pay"]);
  expect(status()).toMatch(/Secrets are missing\. The vault's firewall keeps you out/);
});

// What the details say is as old as the list. A look at the list is a look at the item that is open as well.
test("the details of an item come right by themselves while the vault opens", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Give yourself access" }));
  await screen.findByText(/You have the roles now/);
  go.Items.mockImplementation(async (name, kind) => {
    if (kind === Kind.Key) throw trouble(Reason.NoRole);
    return { items: contents[name].filter((i) => i.kind === kind), next: "" };
  });
  await later(10_100);
  go.Versions.mockRejectedValueOnce(trouble(Reason.NoRole)); // another computer of Azure's, which has not heard of the role yet
  await user.click(screen.getByRole("row", { name: /^db-password\b/ }));
  await later(500);
  const details = () => within(screen.getByRole("region", { name: "db-password" }));
  const refusal = details().getByRole("alert");
  const asked = go.Versions.mock.calls.length;
  await later(10_100); // the next look, which the keys are waited for with
  expect(refusal.isConnected).toBe(true); // until there is an answer, what was said stays
  await later(500);
  expect(go.Versions.mock.calls.length).toBe(asked + 1);
  expect(details().queryByRole("alert")).toBeNull();
  expect(details().getByRole("button", { name: "Edit" }).getAttribute("aria-disabled")).toBe("false");
  // Somebody else saves a new version. The list hears of it with a look, and so do the details.
  const fresh = new Date().toISOString();
  contents["payments-prod"] = contents["payments-prod"].map((i) => (i.name === "db-password" ? { ...i, created: fresh, updated: fresh } : i));
  await later(10_100);
  await later(500);
  expect(go.Versions.mock.calls.length).toBe(asked + 2);
  expect(details().getByRole("button", { name: "Edit" }).getAttribute("aria-disabled")).toBe("false");
  // A look that finds nothing new leaves alone what the user does there: a value that is shown stays.
  await user.click(details().getByRole("button", { name: /^Show/ }));
  await later(500);
  const hide = details().getByRole("button", { name: /^Hide/ });
  await later(10_100);
  await later(500);
  expect(go.Versions.mock.calls.length).toBe(asked + 3);
  expect(hide.isConnected).toBe(true);
});

test("a vault is not called empty while a part of it is missing", async () => {
  contents["payments-prod"] = [item(Kind.Secret, "db-password")];
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Give yourself access" }));
  await screen.findByText(/You have the roles now/);
  go.Items.mockImplementation(async (_, kind) => {
    if (kind === Kind.Secret) throw trouble(Reason.NoRole);
    return { items: [], next: "" };
  });
  await later(10_100);
  expect(screen.getByText(/Secrets are still missing/)).toBeTruthy();
  expect(screen.queryByText("This vault is empty")).toBeNull();
});

// A role can be given twice. A firewall goes to Azure as a whole, made from the rules that it had a moment before,
// so nobody is told that it is safe to send one again: Go names the address that the rule was for.
test.each([
  ["Give yourself access", "GrantAccess", trouble(Reason.NoRole), trouble(Reason.Unsure), "Azure may have made the change, or a part of it. You can safely try again."],
  [
    "Let this address through",
    "AllowAddress",
    trouble(Reason.Firewall, { address: "203.0.113.7", public: true }),
    trouble(Reason.Unsure, { address: "203.0.113.7", public: true }),
    "The firewall may have a rule for 203.0.113.7 by now. The vault's networking in the Azure portal shows which rules it has: look at them before you try again.",
  ],
] as const)("without an answer, nobody knows whether it worked: %s", async (label, call, problem, unclear, says) => {
  go.Items.mockRejectedValue(problem);
  go[call].mockRejectedValue(unclear);
  const user = await open("payments-prod");
  const button = await screen.findByRole("button", { name: label });
  const before = go.Items.mock.calls.length;
  await user.click(button);
  expect((await screen.findByText(says)).closest("[role=alert]")).toBeTruthy();
  expect(go.Items.mock.calls.length).toBeGreaterThan(before); // only the vault knows
  expect(screen.queryByText(/Waiting/)).toBeNull();
  expect(await screen.findByRole("button", { name: label })).toBeTruthy();
});

// What comes back without a word of Go's, such as a crash in Go, is no answer of Go's either. Go has named no address
// then, so the window names the one that the vault has refused: the rule would have been for that one.
test.each([
  ["Give yourself access", "GrantAccess", trouble(Reason.NoRole), "Azure may have made the change, or a part of it. You can safely try again."],
  [
    "Let this address through",
    "AllowAddress",
    trouble(Reason.Firewall, { address: "203.0.113.7", public: true }),
    "The firewall may have a rule for 203.0.113.7 by now. The vault's networking in the Azure portal shows which rules it has: look at them before you try again.",
  ],
] as const)("a change of who can use the vault that ends without a word of Go's is one without a clear answer: %s", async (label, call, problem, says) => {
  go.Items.mockRejectedValue(problem);
  go[call].mockRejectedValue(new Error("runtime error: index out of range"));
  const user = await open("payments-prod");
  const button = await screen.findByRole("button", { name: label });
  const before = go.Items.mock.calls.length;
  await user.click(button);
  expect((await screen.findByText(says)).closest("[role=alert]")!.textContent).toMatch(/^It is not clear whether that worked/);
  await waitFor(() => expect(go.Items.mock.calls.length).toBeGreaterThan(before)); // only the vault knows
  expect(screen.queryByText(/Waiting/)).toBeNull();
  expect(await screen.findByRole("button", { name: label })).toBeTruthy();
});

test("access is asked for once at a time", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  go.GrantAccess.mockImplementation(never);
  const user = await open("payments-prod");
  expect((await screen.findByRole("alert")).textContent).toMatch(/If you manage it yourself/);
  await user.click(screen.getByRole("button", { name: "Give yourself access" }));
  await user.click(screen.getByRole("button", { name: "Asking Azure…" }));
  expect(go.GrantAccess).toHaveBeenCalledOnce();
});

test("waiting for access ends after ten minutes, and when something else is in the way", async () => {
  go.Items.mockRejectedValue(trouble(Reason.Firewall, { address: "203.0.113.7", public: true }));
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Let this address through" }));
  expect(go.AllowAddress).toHaveBeenCalledExactlyOnceWith("payments-prod");
  expect(await screen.findByText(/a few minutes/)).toBeTruthy();
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await later(10_100);
  expect(screen.queryByText(/is open/)).toBeNull();
  await user.click(await screen.findByRole("button", { name: "Give yourself access" }));
  expect(await screen.findByText(/You have the roles now/)).toBeTruthy();
  for (let i = 0; i < 61; i++) await later(10_100);
  expect(screen.getByRole("button", { name: "Give yourself access" })).toBeTruthy();
  const tries = go.Items.mock.calls.length;
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(tries);
});

test("access is only offered where Strongroom can give it", async () => {
  const user = start();
  const offered = async (vault: string, problem: Error) => {
    go.Items.mockRejectedValue(problem);
    const box = await screen.findByRole("searchbox", { name: "Find a vault" });
    await user.clear(box);
    await user.type(box, `${vault}{Enter}`);
    const alert = await screen.findByRole("alert");
    const buttons = within(alert).getAllByRole("button").map((b) => b.textContent);
    await user.keyboard("{Control>}w{/Control}");
    return buttons;
  };
  await screen.findByRole("button", { name: "payments-prod" });
  expect(await offered("payments-prod", trouble(Reason.NoRole))).toEqual(["Give yourself access", "Try again"]);
  expect(await offered("payments-prod", trouble(Reason.NoPolicy))).toEqual(["Give yourself an access policy…", "Try again"]);
  expect(await offered("payments-prod", trouble(Reason.Firewall, { address: "203.0.113.7", public: true }))).toEqual(["Let this address through", "Try again"]);
  expect(await offered("payments-prod", trouble(Reason.Firewall, { address: "10.0.0.1" }))).toEqual(["Try again"]); // no firewall takes that
  expect(await offered("payments-prod", trouble(Reason.Firewall))).toEqual(["Try again"]);
  expect(await offered("not-listed", trouble(Reason.NoRole))).toEqual(["Try again"]);
  expect(await offered("not-listed", trouble(Reason.NoPolicy))).toEqual(["Try again"]);
});

test("who may not give access is told so", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  go.GrantAccess.mockRejectedValue(trouble(Reason.NotAllowed));
  const user = await open("payments-prod");
  const button = await screen.findByRole("button", { name: "Give yourself access" });
  const before = go.Items.mock.calls.length;
  await user.click(button);
  expect(await screen.findByText("You may not change who can use this vault")).toBeTruthy();
  expect(go.Items.mock.calls.length).toBe(before); // a no has changed nothing
  expect(screen.queryByText(/You have the roles now/)).toBeNull();
  expect(screen.getByRole("button", { name: "Give yourself access" })).toBeTruthy(); // later perhaps
});

test("the public part of a key or certificate is saved as a file", async () => {
  const user = await open("payments-prod", "signing");
  // What was saved of one version says nothing about another.
  const both = async (save: string, file: string) => {
    await user.click(await screen.findByRole("button", { name: save }));
    expect(await screen.findByText(file)).toBeTruthy();
    await user.click(await screen.findByTitle(older));
    expect(await screen.findByRole("button", { name: save })).toBeTruthy();
    expect(screen.queryByText(file)).toBeNull();
    await user.click(screen.getByRole("button", { name: save }));
    expect(await screen.findByText(file)).toBeTruthy();
  };
  await both("Save public key", "signing.pem");
  expect(go.ExportKey.mock.calls).toEqual([["payments-prod", "signing", ""], ["payments-prod", "signing", older]]);
  await user.click(screen.getByRole("row", { name: /^pay/ }));
  expect(screen.queryByText("signing.pem")).toBeNull();
  await both("Save certificate", "pay.crt");
  expect(go.ExportCertificate.mock.calls).toEqual([["payments-prod", "pay", "", false], ["payments-prod", "pay", older, false]]);
  expect(screen.queryByRole("button", { name: "Copy its password" })).toBeNull();
  expect(bar()).toBe("");
});

test("a key without a public part has nothing to save", async () => {
  go.KeyDetails.mockResolvedValue({ type: "oct-HSM", operations: ["wrapKey"], publicKey: "" });
  await open("payments-prod", "signing");
  expect(await screen.findByText("oct-HSM")).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Save public key" })).toBeNull();
});

test("a private key is saved with a password, which goes to the clipboard", async () => {
  const user = await open("payments-prod", "pay");
  await user.click(screen.getByRole("button", { name: "Copy db-password" }));
  await waitFor(() => expect(bar()).toBe("db-password from payments-prod is on the clipboard."));
  await user.click(await screen.findByRole("button", { name: "Save with private key" }));
  expect(go.ExportCertificate).toHaveBeenCalledExactlyOnceWith("payments-prod", "pay", "", true);
  const saved = (await screen.findByText("pay.pfx")).closest("[role=status]")!.textContent;
  expect(saved).toBe("Saved as pay.pfx. Its password has been copied. Put that somewhere safe before you close these details: without it, nobody can open the file.");
  expect(bar()).toBe("The password for pay.pfx is on the clipboard.");
  await later(31_000);
  go.OnClipboard.mockResolvedValue(false);
  await later(1_100);
  expect(bar()).toBe("");
  go.OnClipboard.mockResolvedValue(true);
  await user.click(screen.getByRole("button", { name: "Copy its password" }));
  expect(go.CopyPassword).toHaveBeenCalledOnce();
  await waitFor(() => expect(bar()).toBe("The password for pay.pfx is on the clipboard."));

  // Go forgets the password with the session.
  go.Copy.mockRejectedValue(trouble(Reason.SignIn, { signIn: "again" }));
  await user.click(screen.getByRole("button", { name: "Copy db-password" }));
  await user.click(await screen.findByRole("button", { name: "Sign in" }));
  await waitFor(() => expect(screen.queryByRole("button", { name: "Copy its password" })).toBeNull());
  expect(await screen.findByRole("button", { name: "Save with private key" })).toBeTruthy();
});

test("a private key that Azure keeps to itself is not offered", async () => {
  const info = await go.CertificateDetails("", "", "");
  go.CertificateDetails.mockResolvedValue({ ...info, exportable: false });
  await open("payments-prod", "pay");
  expect(await screen.findByRole("button", { name: "Save certificate" })).toBeTruthy();
  expect(screen.queryByRole("button", { name: "Save with private key" })).toBeNull();
});

test("a missing role for details and files", async () => {
  const refuse = trouble(Reason.NoRole);
  const role = async () => (await screen.findByRole("alert")).textContent!.match(/for the role (.*?)\. A new role/)?.[1];
  go.ExportCertificate.mockRejectedValue(refuse);
  const user = await open("payments-prod", "pay");
  await user.click(await screen.findByRole("button", { name: "Save with private key" }));
  expect(await role()).toBe("Key Vault Certificate User");
  go.KeyDetails.mockRejectedValue(refuse);
  await user.click(screen.getByRole("row", { name: /^signing/ }));
  expect(await role()).toBe("Key Vault Reader");
});

test("signing in again takes a solved problem away", async () => {
  go.ExportKey.mockRejectedValueOnce(trouble(Reason.SignIn, { signIn: "again" }));
  const user = await open("payments-prod", "signing");
  await user.click(await screen.findByRole("button", { name: "Save public key" }));
  await user.click(await screen.findByRole("button", { name: "Sign in" }));
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(await screen.findByRole("button", { name: "Save public key" })).toBeTruthy();
});

test("files that were not saved", async () => {
  const user = await open("payments-prod", "pay");
  const save = async () => user.click(await screen.findByRole("button", { name: "Save with private key" }));
  go.ExportCertificate.mockRejectedValueOnce(trouble(Reason.Other, { message: "the disk is full" }));
  await save();
  expect((await screen.findByRole("alert")).textContent).toMatch(/The disk is full/);
  go.ExportCertificate.mockResolvedValueOnce(null); // nobody has chosen a place
  await save();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.queryByText(/Saved/)).toBeNull();
  expect(bar()).toBe("");
  await user.click(screen.getByRole("button", { name: "Save certificate" }));
  expect(await screen.findByText("pay.crt")).toBeTruthy();
  go.ExportCertificate.mockImplementation(never);
  await save();
  expect(screen.queryByText("pay.crt")).toBeNull(); // that was the last one
  await save(); // once is enough
  expect(go.ExportCertificate).toHaveBeenCalledTimes(4);
  await user.click(screen.getByRole("button", { name: "Close details" }));
  expect(cancelled).toContain("ExportCertificate");
});

// Azure takes no more, and Go does not ask about what no question can show.
test("a content type has an end", async () => {
  const user = await open("payments-prod");
  await create(user);
  await user.type(box().getByLabelText("Content type"), "x".repeat(300));
  expect(text("Content type")).toHaveLength(255);
});
