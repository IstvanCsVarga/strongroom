import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, test } from "vitest";
import { Kind, Reason } from "./api";
import { cancelled, contents, go, item, trouble } from "./test/go";
import { open, start } from "./test/setup";

type User = ReturnType<typeof start>;

const rows = () => screen.queryAllByRole("row").slice(1).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());
const box = () => within(screen.getByRole("dialog"));
const closed = () => waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
const never = () => new Promise<never>(() => {});
const menu = () => screen.queryByRole("menu");
const entry = (name: string) => within(screen.getByRole("menu")).getByRole("menuitem", { name });
const more = () => screen.findByRole("button", { name: "Create something else" });
const name = () => box().getByLabelText<HTMLInputElement>("Name");
const radio = (label: string) => box().getByRole<HTMLInputElement>("radio", { name: label });
const chosen = (group: string) => within(box().getByRole("radiogroup", { name: group })).getAllByRole<HTMLInputElement>("radio").map((r) => `${r.labels![0].textContent}${r.checked ? " (chosen)" : ""}`);
const create = () => box().getByRole("button", { name: "Create" });
const reads = () => go.Items.mock.calls.filter(([, kind]) => kind === Kind.Key).length;

/** begin opens the dialog for a new key, and types a name for it. */
const begin = async (user: User, called = "tls-signing") => {
  await user.click(await more());
  await user.click(entry("New key…"));
  if (called) await user.type(name(), called);
};

/** unsure has Go say once that nobody knows whether Azure has made the key. The made-up vault has it then, or not. */
const unsure = (made: boolean, more = {}) =>
  go.CreateKey.mockImplementationOnce(async (vault, spec) => {
    if (made) contents[vault] = [...contents[vault], item(Kind.Key, spec.name)];
    throw trouble(Reason.Unsure, more);
  });

/** slowly holds the lists of keys back until what it returns is called. */
const slowly = () => {
  const waiting: (() => void)[] = [];
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (args[1] === Kind.Key) await new Promise<void>((resolve) => waiting.push(resolve));
    return real(...args);
  });
  return () => act(async () => waiting.splice(0).forEach((arrive) => arrive()));
};

/** escape is what the key does to a dialog. It tells whether the dialog has let it. */
const escape = () => {
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  if (!fireEvent(dialog, new Event("cancel", { cancelable: true }))) return false;
  dialog.close();
  fireEvent(dialog, new Event("close"));
  return true;
};

// "New secret" is what most people come for, and the tests in a real window press it. What else a vault can get is one step further.
test("a button beside New secret opens a menu with what else can be made", async () => {
  const user = await open("payments-prod");
  const button = await more();
  expect(button.title).toBe("Create something else");
  expect(button.previousElementSibling).toBe(screen.getByRole("button", { name: "New secret" }));
  expect([button.getAttribute("aria-haspopup"), button.getAttribute("aria-expanded")]).toEqual(["menu", "false"]);
  await user.click(button);
  expect(screen.getByRole("menu", { name: "Create something else" })).toBeTruthy();
  expect(button.getAttribute("aria-expanded")).toBe("true");
  expect(within(menu()!).getAllByRole("menuitem").map((e) => e.textContent)).toEqual(["New key…"]);
  expect(document.activeElement).toBe(entry("New key…"));
  // The keyboard goes back to where it came from.
  await user.keyboard("{Escape}");
  expect(menu()).toBeNull();
  expect(document.activeElement).toBe(button);
  // It opens with the keyboard as well, and a second click closes it.
  await user.keyboard("{Enter}");
  expect(menu()).toBeTruthy();
  await user.click(button);
  expect(menu()).toBeNull();
  await user.click(button);
  await user.click(entry("New key…"));
  expect(menu()).toBeNull();
  expect(screen.getByRole("dialog", { name: "New key in payments-prod" })).toBeTruthy();
  expect(go.CreateKey).not.toHaveBeenCalled();
});

test("where nothing can be added, nothing else can be made either", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await open("payments-prod");
  await screen.findByText(/none of yours/);
  expect(screen.queryByRole("button", { name: "Create something else" })).toBeNull();
});

test("a new key is asked for as it was chosen, and opened", async () => {
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(5));
  // What the user was looking for would hide it.
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "pass");
  await user.click(screen.getByRole("button", { name: "Secrets 3" }));
  await begin(user);
  // The browser gives the keyboard to the first thing in a dialog that can take it. The made-up browser of the tests does not.
  expect(screen.getByRole("dialog").querySelector("input, button, select, textarea, [tabindex]")).toBe(name());
  expect(chosen("Kind")).toEqual(["RSA (chosen)", "Elliptic curve"]);
  expect(chosen("Size")).toEqual(["2048 bits (chosen)", "3072 bits", "4096 bits"]);
  expect(box().queryByRole("radiogroup", { name: "Curve" })).toBeNull();
  await user.click(radio("Elliptic curve"));
  expect(chosen("Curve")).toEqual(["P-256 (chosen)", "P-384", "P-521"]);
  expect(box().queryByRole("radiogroup", { name: "Size" })).toBeNull();
  await user.click(radio("P-384"));
  await user.click(box().getByRole("checkbox", { name: "Expires" }));
  fireEvent.change(box().getByLabelText("Expires, date and time"), { target: { value: "2027-01-31T09:30" } });
  go.Items.mockImplementation(never); // it does not take the whole list to see it
  await user.click(create());
  expect(go.CreateKey).toHaveBeenCalledExactlyOnceWith("payments-prod", { name: "tls-signing", kind: "EC", size: 0, curve: "P-384", expires: new Date("2027-01-31T09:30").toISOString() });
  await closed();
  expect(screen.getByRole("region", { name: "tls-signing" })).toBeTruthy();
  expect(screen.getByRole("row", { name: /^tls-signing/ }).getAttribute("aria-selected")).toBe("true");
  expect(rows()).toHaveLength(6);
  expect(screen.getByText("The key tls-signing was created.").closest("[role=status]")).toBeTruthy();
});

test("a new key is an RSA key of 2048 bits that does not expire, unless something else is chosen", async () => {
  const user = await open("payments-prod");
  await begin(user);
  await user.click(create());
  expect(go.CreateKey).toHaveBeenLastCalledWith("payments-prod", { name: "tls-signing", kind: "RSA", size: 2048, curve: "", expires: null });
  await closed();
  // What was chosen for the other kind is not sent along: Go refuses a key that has both.
  await begin(user, "tls-wrapping");
  await user.click(radio("Elliptic curve"));
  await user.click(radio("P-521"));
  await user.click(radio("RSA"));
  await user.click(radio("4096 bits"));
  await user.click(create());
  expect(go.CreateKey).toHaveBeenLastCalledWith("payments-prod", { name: "tls-wrapping", kind: "RSA", size: 4096, curve: "", expires: null });
  await closed();
  expect(go.CreateKey).toHaveBeenCalledTimes(2);
});

// Go's question says the same, in the same words, and asks Azure for just that.
test("the dialog says what a key of the chosen kind can be used for", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const kind = box().getByRole("radiogroup", { name: "Kind" });
  const said = () => document.getElementById(kind.getAttribute("aria-describedby")!)!.textContent;
  expect(said()).toBe("It can be used for: encrypt, decrypt, sign, verify, wrapKey, unwrapKey.");
  await user.click(radio("Elliptic curve"));
  expect(said()).toBe("It can be used for: sign, verify.");
});

// Go checks the name as well. The dialog says what is wrong with it before anybody is asked.
test("a key with a name that Key Vault does not take is not asked for", async () => {
  const user = await open("payments-prod");
  await begin(user, "");
  await user.click(create());
  await user.type(name(), "tls_signing");
  await user.click(create());
  expect(name().matches(":invalid")).toBe(true);
  expect(name().title).toBe("Letters, digits and hyphens");
  await user.click(box().getByRole("checkbox", { name: "Expires" }));
  await user.clear(name());
  await user.type(name(), "tls-signing");
  await user.click(create()); // a date that was asked for and not given
  expect(go.CreateKey).not.toHaveBeenCalled();
  // What the user types would end up in the system's word lists and forms.
  expect(["autocomplete", "autocorrect", "autocapitalize", "spellcheck"].map((a) => name().getAttribute(a))).toEqual(["off", "off", "off", "false"]);
});

test("while Go looks and asks, the dialog waits, and a no leaves it as it was", async () => {
  let answer!: (key: null) => void;
  go.CreateKey.mockImplementation(() => new Promise((resolve) => (answer = resolve)));
  const user = await open("payments-prod");
  await begin(user);
  await user.keyboard("{Enter}");
  expect(box().getByRole("status").textContent).toBe("Asking Azure…");
  expect(document.activeElement).toBe(create()); // the keyboard does not get lost
  expect(create().getAttribute("aria-disabled")).toBe("true");
  await user.click(create());
  await user.keyboard("{Enter}");
  expect(go.CreateKey).toHaveBeenCalledOnce(); // once is enough
  // Nothing can be changed, and Escape does not take away what waits for the answer.
  await user.type(name(), "-and-more");
  await user.click(radio("Elliptic curve"));
  expect([name().value, radio("RSA").checked]).toEqual(["tls-signing", true]);
  expect(escape()).toBe(false);
  expect(screen.getByRole("dialog", { name: "New key in payments-prod" })).toBeTruthy();
  const read = reads();
  await act(async () => answer(null)); // the user has said no
  expect(box().getByRole("status").textContent).toBe("");
  expect(box().queryByRole("alert")).toBeNull();
  expect(create().getAttribute("aria-disabled")).toBe("false");
  await user.type(name(), "-2");
  expect(name().value).toBe("tls-signing-2");
  expect(reads()).toBe(read); // nothing has changed
  expect(escape()).toBe(true);
  await closed();
  expect(rows()).toHaveLength(5);
});

// A key that is held down presses again and again. After a quick no, the next of them would ask once more.
test("Enter that is held down asks once", async () => {
  go.CreateKey.mockResolvedValue(null);
  const user = await open("payments-prod");
  await begin(user);
  // What a browser makes of Enter in a form: it presses the form's button, unless the page has taken the key.
  const enter = (repeat = false) => fireEvent.keyDown(document.activeElement!, { key: "Enter", repeat }) && fireEvent.click(create());
  const answered = () => waitFor(() => expect(create().getAttribute("aria-disabled")).toBe("false"));
  for (const at of [name(), create()]) {
    go.CreateKey.mockClear();
    at.focus();
    enter();
    expect(create().getAttribute("aria-disabled")).toBe("true");
    await answered(); // the user has said no
    for (let i = 0; i < 5; i++) enter(true);
    expect(go.CreateKey).toHaveBeenCalledOnce();
    enter(); // let go, and pressed anew
    expect(go.CreateKey).toHaveBeenCalledTimes(2);
    await answered();
  }
});

test("giving up while Go looks and asks has the vault read again", async () => {
  go.CreateKey.mockImplementation(never);
  const user = await open("payments-prod");
  await begin(user);
  await user.click(create());
  const read = reads();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await closed();
  expect(cancelled).toContain("CreateKey");
  await waitFor(() => expect(reads()).toBeGreaterThan(read)); // it may have been too late
  expect(screen.queryByRole("alert")).toBeNull();
});

test("a key that was not made says why, in Go's words", async () => {
  const user = await open("payments-prod");
  await begin(user);
  for (const [problem, what] of [
    [trouble(Reason.NoRole), /^You may not change keys here.*Key Vault Crypto Officer/],
    [trouble(Reason.NoPolicy), /the permission Create for keys/],
    [trouble(Reason.Exists, { message: "payments-prod already has a key named tls-signing. Open that key to give it a new version" }), /^There is a key with this name already\s*Payments-prod already has a key named tls-signing\. Open that key to give it a new version\.$/],
    [trouble(Reason.Deleted), /^Something deleted has this name/],
    [trouble(Reason.Other, { message: "a new key cannot expire in the past. Choose a later date, or none" }), /^That did not work\s*A new key cannot expire in the past\. Choose a later date, or none$/],
    [trouble(Reason.Unreachable), /^No answer from payments-prod/],
  ] as const) {
    go.CreateKey.mockRejectedValueOnce(problem);
    await user.click(create());
    expect((await box().findByRole("alert")).textContent).toMatch(what);
  }
  expect(name().value).toBe("tls-signing");
  expect(reads()).toBe(1); // none of these has changed anything
  go.CreateKey.mockImplementation(never);
  await user.click(create());
  expect(box().queryByRole("alert")).toBeNull(); // that was about the last try
});

test("text from Go about a key is never markup", async () => {
  const evil = `<img src=x onerror="document.title='owned'"><b>bold</b>`;
  go.CreateKey.mockRejectedValue(trouble(Reason.Exists, { message: evil }));
  const user = await open("payments-prod");
  await begin(user);
  await user.click(create());
  expect((await box().findByRole("alert")).textContent).toContain(evil);
  expect(document.querySelector("img, b")).toBeNull();
});

// Nobody knows then whether Azure has made the key. Asked once more, it could not be told any more which try has made it.
test("after no clear answer the vault is read again, and the same key is not asked for until its list is there", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const arrive = slowly();
  const read = reads();
  unsure(false);
  await user.click(create());
  expect((await box().findByRole("alert")).textContent).toMatch(/^It is not clear whether that worked\s*The key may have been created\. Strongroom reads the vault again to see whether it is there\./);
  await waitFor(() => expect(reads()).toBe(read + 1));
  const offered = () => create().getAttribute("aria-disabled") === "false";
  expect(offered()).toBe(false);
  await user.click(create());
  await user.type(name(), "{Enter}");
  expect(go.CreateKey).toHaveBeenCalledOnce();
  // Something else can be asked for, but not the same thing by another way.
  await user.type(name(), "-2");
  expect(offered()).toBe(true);
  await user.type(name(), "{Backspace}{Backspace}");
  expect(offered()).toBe(false);
  await user.click(radio("3072 bits"));
  expect(offered()).toBe(true);
  await user.click(radio("2048 bits"));
  expect(offered()).toBe(false);
  // The list is there, and it has no such key. Go looks once more before it makes one.
  await arrive();
  await waitFor(() => expect(offered()).toBe(true));
  expect(box().getByRole("alert").textContent).toMatch(/^The list has no such key\s*The vault was read again, and it lists no key called tls-signing\. You can try again: Strongroom looks first whether the name is still free\./);
  expect(screen.getByRole("dialog", { name: "New key in payments-prod" })).toBeTruthy();
  await user.click(create());
  expect(go.CreateKey).toHaveBeenCalledTimes(2);
  await arrive();
  await closed();
  expect(screen.getByRole("row", { name: /^tls-signing/ }).getAttribute("aria-selected")).toBe("true");
});

test("after no clear answer, a key that the list has then is shown as the one that was made", async () => {
  const user = await open("payments-prod");
  await user.type(screen.getByRole("searchbox", { name: "Find in payments-prod" }), "pass"); // which would hide it
  await begin(user);
  const arrive = slowly();
  unsure(true, { intercepted: true });
  await user.click(create());
  expect((await box().findByRole("alert")).textContent).toMatch(/Something on your network answered instead of Azure\. The key may have been created\./);
  expect(screen.queryByRole("row", { name: /^tls-signing/ })).toBeNull();
  await arrive();
  await closed();
  expect(screen.getByRole("region", { name: "tls-signing" })).toBeTruthy();
  expect(screen.getByRole("row", { name: /^tls-signing/ }).getAttribute("aria-selected")).toBe("true");
  expect(screen.getByText("The key tls-signing was created.").closest("[role=status]")).toBeTruthy();
  expect(go.CreateKey).toHaveBeenCalledOnce();
});

// What has kept the answer away often keeps the list away as well.
test("after no clear answer, a list that cannot be read says nothing about the key", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (args[1] === Kind.Key) throw trouble(Reason.Unreachable);
    return real(...args);
  });
  unsure(true);
  await user.click(create());
  await waitFor(() => expect(box().getAllByRole("alert").map((a) => a.textContent)).toEqual([expect.stringMatching(/^It is not clear whether that worked/), expect.stringMatching(/^No answer from payments-prod/)]));
  expect(create().getAttribute("aria-disabled")).toBe("true");
  await user.click(create());
  expect(go.CreateKey).toHaveBeenCalledOnce();
  // The dialog has the way to read it once more.
  go.Items.mockImplementation(real);
  await user.click(box().getByRole("button", { name: "Try again" }));
  await closed();
  expect(screen.getByRole("region", { name: "tls-signing" })).toBeTruthy();
  expect(go.CreateKey).toHaveBeenCalledOnce();
});

test("after no clear answer, what the user has typed since stays, and the key that was made shows behind it", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const arrive = slowly();
  unsure(true);
  await user.click(create());
  await box().findByRole("alert");
  await user.type(name(), "-2");
  await arrive();
  await waitFor(() => expect(rows()).toContain("tls-signing"));
  expect(name().value).toBe("tls-signing-2");
  expect(box().queryByRole("alert")).toBeNull(); // that is settled
  expect(create().getAttribute("aria-disabled")).toBe("false");
});
