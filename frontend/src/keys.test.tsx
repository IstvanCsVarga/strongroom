import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, onTestFinished, test } from "vitest";
import { Kind, Reason } from "./api";
import { cancelled, contents, days, go, item, trouble } from "./test/go";
import { later, open, start } from "./test/setup";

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

const details = (of: string) => within(screen.getByRole("region", { name: of }));
const versions = () => within(screen.getByRole("group", { name: "Versions" })).getAllByRole("button");
const rightClick = (user: User, target: Element) => user.pointer({ keys: "[MouseRight]", target });
const row = (called: string) => screen.findByRole("row", { name: new RegExp(`^${called}\\b`) });
const said = (text: string) => screen.queryByText(text)?.closest("[role=status]");
const newest = "3".repeat(32);
const entries = () => within(screen.getByRole("menu")).getAllByRole("menuitem").map((e) => e.textContent);
/** only has the list show one kind, or all of them: a row does not say in words which kind it is. */
const only = (user: User, kind: string) => user.click(screen.getByRole("button", { name: new RegExp(`^${kind}`) }));
const named = (called: string) => rows().filter((r) => r === called).length;
/** paste puts an address of payments-prod into the search for vaults, as from the clipboard, and presses Enter. */
const paste = async (user: User, path: string) => {
  const search = await screen.findByRole("searchbox", { name: "Find a vault" });
  await user.clear(search);
  await user.click(search);
  await user.paste(`https://payments-prod.vault.azure.net/${path}`);
  await user.keyboard("{Enter}");
};
/** held has Go wait once with its answer to a deletion, until what it returns is called with that answer. After a yes, the made-up vault has deleted it. */
const held = (call: typeof go.DeleteKey) => {
  let answer!: (how: boolean | Error) => void;
  const real = call.getMockImplementation()!;
  call.mockImplementationOnce(async (...args) => {
    const how = await new Promise<boolean | Error>((resolve) => (answer = resolve));
    if (how instanceof Error) throw how;
    return how && real(...args);
  });
  return (how: boolean | Error) => act(async () => answer(how));
};

/** waits has Go wait with its answer about a new version until what it returns is called. The made-up vault has that version then. */
const waits = () => {
  let answer!: () => void;
  const real = go.NewKeyVersion.getMockImplementation()!;
  go.NewKeyVersion.mockImplementationOnce(async (...args) => {
    await new Promise<void>((resolve) => (answer = resolve));
    const made = await real(...args);
    go.Versions.mockImplementation(async (vault, kind, called) => {
      const now = contents[vault].find((i) => i.kind === kind && i.name === called)!;
      return [{ ...now, version: newest }, { ...now, version: "2".repeat(32), created: days(-300) }, { ...now, version: "1".repeat(32), created: days(-400) }];
    });
    return made;
  });
  return () => act(async () => answer());
};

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

/** revealed lists what a dialog brings into view from now on, by its text. */
const revealed = () => {
  const shown: string[] = [];
  const none = Element.prototype.scrollIntoView;
  onTestFinished(() => void (Element.prototype.scrollIntoView = none));
  Element.prototype.scrollIntoView = function () {
    if (this.closest("dialog")) shown.push(this.textContent);
  };
  return shown;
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
  expect(within(menu()!).getAllByRole("menuitem").map((e) => e.textContent)).toEqual(["New key…", "New certificate…", "Import certificate…"]);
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

// A press on the button closes the menu, and the click at the end of that press is left out: it would open the
// menu again. A press that ends somewhere else has no click.
test("after a press on the button of the menu that has ended elsewhere, the keyboard opens the menu", async () => {
  const user = await open("payments-prod");
  const button = await more();
  await user.click(button);
  await user.pointer([{ keys: "[MouseLeft>]", target: button }, { target: document.body }, { keys: "[/MouseLeft]", target: document.body }]);
  expect(menu()).toBeNull();
  button.focus();
  await user.keyboard("{Enter}");
  expect(menu()).toBeTruthy();
  await user.click(button);
  expect(menu()).toBeNull();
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

// It may have been too late: Go may have sent the key by then.
test("giving up while Go looks and asks has the vault read again, and the vault says what has come of the key", async () => {
  go.CreateKey.mockImplementationOnce(never);
  const user = await open("payments-prod");
  await begin(user);
  await user.click(create());
  const arrive = slowly();
  const read = reads();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await closed();
  expect(cancelled).toContain("CreateKey");
  await waitFor(() => expect(reads()).toBe(read + 1));
  const line = screen.getByText("The key tls-signing may have been created. Strongroom reads the vault again to see whether it is there.").closest("p")!;
  expect([line.className, !!line.closest("[role=status]")]).toEqual(["partly", true]);
  // Until the list is there, the key is not asked for once more.
  await begin(user);
  expect(create().getAttribute("aria-disabled")).toBe("true");
  await user.click(create());
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await closed();
  expect(go.CreateKey).toHaveBeenCalledOnce();
  await arrive();
  expect((await screen.findByText("The vault was read again, and it lists no key called tls-signing.")).closest("[role=status]")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(reads()).toBe(read + 1); // nothing but the giving up has asked for a reading
  await begin(user);
  expect(create().getAttribute("aria-disabled")).toBe("false");
  expect(box().getByRole("status").textContent).toBe(""); // what was said before this dialog is not said in it
});

// Go looks whether the name is free before it makes anything. What the vault had all along is not what was asked for.
test("giving up under a name that the vault had before does not say that a key was created, and opens nothing", async () => {
  go.CreateKey.mockImplementationOnce(never);
  const user = await open("payments-prod", "db-password");
  await row("signing"); // which the vault has had for 300 days
  await begin(user, "Signing");
  await user.click(create());
  const arrive = slowly();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await closed();
  // A dialog that has the name stays open, and says what the vault has.
  await begin(user, "signing");
  expect(create().getAttribute("aria-disabled")).toBe("true");
  await arrive();
  await waitFor(() => expect(create().getAttribute("aria-disabled")).toBe("false"));
  const had = "The vault was read again. It has a key called signing, and it had one of that name before.";
  expect(box().getByRole("status").textContent).toBe(had);
  expect(name().value).toBe("signing");
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await closed();
  const line = screen.getByText(had).closest("p")!;
  expect([line.className, !!line.closest("[role=status]")]).toEqual(["partly", true]);
  expect(screen.queryByText(/was created/)).toBeNull();
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
  expect(go.CreateKey).toHaveBeenCalledOnce();
});

const theirs = (called: string) => `The vault was read again. It has a key called ${called}. Strongroom cannot tell whether that is the one that was asked for, because somebody else may have made it since the vault was read before.`;

// The list in the window can be hours old. Go sends a key only under a name that it has found free a moment before,
// so a key that the list had was gone by then, and the one that the vault has now is not that one.
test("after no clear answer, a key under a name that the list had before is not told as one that the vault had before", async () => {
  const user = await open("payments-prod", "db-password");
  await row("signing");
  contents["payments-prod"] = contents["payments-prod"].filter((i) => i.name !== "signing"); // somebody deletes and purges it
  await begin(user, "signing");
  unsure(true);
  await user.click(create());
  await waitFor(() => expect(box().getByRole("status").textContent).toBe(theirs("signing")));
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await closed();
  expect(screen.getByText(theirs("signing")).closest("p")!.className).toBe("partly");
  expect(screen.queryByText(/had one of that name before|was created/)).toBeNull();
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
});

// The list in the window can be hours old, and Go looks whether the name is free only after its question. Whoever
// gives up while that is open has sent nothing, and the window does not hear whether Go has.
test("giving up under a name that the list did not have does not say that a key was created which the vault has by then, and opens nothing", async () => {
  go.CreateKey.mockImplementationOnce(never); // Go's question is open
  const user = await open("payments-prod", "db-password");
  await row("signing");
  contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Key, "shop", { created: days(-0.125) })]; // somebody else has made it three hours ago
  await begin(user, "shop");
  await user.click(create());
  const arrive = slowly();
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await closed();
  // A dialog that has the name stays open, and says what the vault has.
  await begin(user, "shop");
  await arrive();
  await waitFor(() => expect(box().getByRole("status").textContent).toBe(theirs("shop")));
  expect([name().value, create().getAttribute("aria-disabled")]).toEqual(["shop", "false"]);
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await closed();
  const line = screen.getByText(theirs("shop")).closest("p")!;
  expect([line.className, !!line.closest("[role=status]")]).toEqual(["partly", true]);
  expect(screen.queryByText(/was created/)).toBeNull();
  expect(rows()).toContain("shop");
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
  expect(go.CreateKey).toHaveBeenCalledOnce();
});

// Go sends a key only under a name that it has found free a moment before, and says itself that there was no clear
// answer. What comes back without a word of Go's does not tell that Go has looked, or sent anything.
test("what goes wrong without a word of Go's does not say that a key was created which the vault has by then", async () => {
  const user = await open("payments-prod", "db-password");
  await row("signing");
  await begin(user);
  go.CreateKey.mockImplementationOnce(async (vault, spec) => {
    contents[vault] = [...contents[vault], item(Kind.Key, spec.name)];
    throw new Error("runtime error: index out of range");
  });
  await user.click(create());
  await waitFor(() => expect(box().getByRole("status").textContent).toBe(theirs("tls-signing")));
  expect(box().queryByRole("alert")).toBeNull(); // which has said that nobody knows
  expect(screen.queryByText(/was created/)).toBeNull();
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
});

// Go looks whether the name is free before it makes anything, and what it says then is newer than the list in the window.
test("a name that Go says is taken takes away the line that says that the list has no such key, and has the vault read again", async () => {
  const none = "The vault was read again, and it lists no key called tls-signing.";
  const user = await open("payments-prod");
  await begin(user);
  unsure(false);
  await user.click(create());
  expect(await screen.findByText(none)).toBeTruthy();
  const read = reads();
  go.CreateKey.mockImplementationOnce(async (vault, spec) => {
    contents[vault] = [...contents[vault], item(Kind.Key, spec.name)];
    throw trouble(Reason.Exists, { message: "payments-prod already has a key named tls-signing. Open that key to give it a new version" });
  });
  await user.click(create());
  expect((await box().findByRole("alert")).textContent).toMatch(/already has a key named tls-signing/);
  expect(screen.queryByText(none)).toBeNull();
  await row("tls-signing");
  expect(reads()).toBe(read + 1);
  // What Go refuses for another reason says nothing about the key, and the line of another key stays.
  await user.type(name(), "-2");
  unsure(false);
  await user.click(create());
  const other = "The vault was read again, and it lists no key called tls-signing-2.";
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/^The list has no such key/));
  go.CreateKey.mockRejectedValueOnce(trouble(Reason.NoRole));
  await user.click(create());
  await waitFor(() => expect(box().getByRole("alert").textContent).not.toMatch(/^The list has no such key/));
  expect(screen.getByText(other)).toBeTruthy();
});

// What the vault says of keys and certificates stays until the user turns to something in it. A vault without
// items has nothing to turn to, and what somebody has typed into the search is not to go for it.
test("Escape takes away what the vault says of keys and certificates when nothing is selected, and only after that what was typed into the search", async () => {
  const lines = () => [...document.querySelectorAll("[role=tabpanel]:not([hidden]) [role=status] .partly")].map((p) => p.textContent);
  const none = (called: string) => `The vault was read again, and it lists no key called ${called}.`;
  const user = await open("sandbox");
  const search = screen.getByRole<HTMLInputElement>("searchbox", { name: "Find in sandbox" });
  await user.type(search, "x");
  for (const called of ["a", "b"]) {
    go.CreateKey.mockImplementationOnce(never);
    await begin(user, called);
    await user.click(create());
    await user.click(box().getByRole("button", { name: "Cancel" }));
    await closed();
  }
  await waitFor(() => expect(lines()).toEqual([none("a"), none("b")]));
  await later(500); // a press that comes as a dialog goes was meant for the dialog
  await user.keyboard("{Escape}");
  expect([lines(), search.value]).toEqual([[], "x"]);
  await user.keyboard("{Escape}");
  expect(search.value).toBe("");
});

// The key that closes a dialog is still down when the dialog has gone. And whoever presses it once more to get out
// of a dialog that waits for Go meets the vault if Go answers just then: nobody sees in less than half a second
// that the dialog has gone. Neither press was meant for the vault.
test("Escape that is held down, or that comes within half a second after a dialog has closed, takes nothing away from the vault", async () => {
  const lines = () => [...document.querySelectorAll("[role=tabpanel]:not([hidden]) [role=status] .partly")].map((p) => p.textContent);
  const none = (called: string) => `The vault was read again, and it lists no key called ${called}.`;
  const user = await open("sandbox");
  const search = screen.getByRole<HTMLInputElement>("searchbox", { name: "Find in sandbox" });
  await user.type(search, "x");
  const give = async (called: string) => {
    go.CreateKey.mockImplementationOnce(never);
    await begin(user, called);
    await user.click(create());
    await user.click(box().getByRole("button", { name: "Cancel" }));
  };
  await give("a");
  await waitFor(() => expect(lines()).toEqual([none("a")]));
  await later(1000);
  fireEvent.keyDown(document.body, { key: "Escape", repeat: true });
  expect([lines(), search.value]).toEqual([[none("a")], "x"]);
  await give("b");
  fireEvent.keyDown(document.body, { key: "Escape" });
  await waitFor(() => expect(lines()).toEqual([none("a"), none("b")]));
  expect(search.value).toBe("x");
  // After that, the key is the vault's again.
  await later(500);
  await user.keyboard("{Escape}");
  expect([lines(), search.value]).toEqual([[], "x"]);
});

test("a key that was not made says why, in Go's words", async () => {
  const user = await open("payments-prod");
  await begin(user);
  for (const [problem, what] of [
    [trouble(Reason.NoRole), /^You may not change keys here.*Key Vault Crypto Officer/],
    // Before it makes a key, Go lists the versions of the name.
    [trouble(Reason.NoPolicy), /Ask someone who manages it for the permissions List and Create for keys\./],
    [trouble(Reason.Exists, { message: "payments-prod already has a key named tls-signing. Open that key to give it a new version" }), /^There is a key with this name already\s*payments-prod already has a key named tls-signing\. Open that key to give it a new version\.$/], // the vault is spelled as it is
    [trouble(Reason.Deleted), /^Something deleted has this name/],
    [trouble(Reason.Other, { message: "a new key cannot expire in the past. Choose a later date, or none" }), /^That did not work\s*A new key cannot expire in the past\. Choose a later date, or none$/],
    [trouble(Reason.Unreachable), /^No answer from payments-prod/],
  ] as const) {
    go.CreateKey.mockRejectedValueOnce(problem);
    await user.click(create());
    expect((await box().findByRole("alert")).textContent).toMatch(what);
  }
  expect(name().value).toBe("tls-signing");
  expect(reads()).toBe(2); // none of these has changed anything. The list does not have the name that Go says is taken, so it was read once more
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
  // A key of another name can be asked for. To Azure the name is the key, in any capitals and whatever else is chosen for it.
  await user.type(name(), "-2");
  expect(offered()).toBe(true);
  await user.type(name(), "{Backspace}{Backspace}");
  expect(offered()).toBe(false);
  await user.click(radio("3072 bits"));
  expect(offered()).toBe(false);
  await user.click(radio("Elliptic curve"));
  expect(offered()).toBe(false);
  await user.clear(name());
  await user.type(name(), "TLS-Signing");
  expect(offered()).toBe(false);
  await user.click(create());
  expect(go.CreateKey).toHaveBeenCalledOnce();
  await user.clear(name());
  await user.type(name(), "tls-signing");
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

// Where the dialog had the name of the key, the vault says as news that it was created. That is true for as long
// as the lists have the key, as every line is that says that the vault has a thing.
test("the news that a key was created goes when a later reading has no key of that name any more", async () => {
  const user = await open("payments-prod");
  const refresh = () => user.click(screen.getByRole("button", { name: "Refresh" }));
  const real = go.Items.getMockImplementation()!;
  for (const called of ["shop", "shop-2"]) {
    await begin(user, called);
    if (called === "shop-2") unsure(true); // told by the reading after no clear answer
    await user.click(create());
    await closed();
    const news = `The key ${called} was created.`;
    await waitFor(() => expect(said(news)).toBeTruthy());
    // A reading that has the key leaves the news, and so does a list that cannot be read: it says nothing.
    await refresh();
    await later(100);
    expect([rows().includes(called), !!said(news)]).toEqual([true, true]);
    contents["payments-prod"] = contents["payments-prod"].filter((i) => i.name !== called); // somebody deletes the key
    go.Items.mockImplementation(async (...args) => {
      if (args[1] === Kind.Key) throw trouble(Reason.Unreachable);
      return real(...args);
    });
    await refresh();
    await screen.findByText(/^Keys are missing\./);
    await later(100);
    expect(said(news)).toBeTruthy();
    go.Items.mockImplementation(real);
    await refresh();
    await waitFor(() => expect(rows()).not.toContain(called));
    await waitFor(() => expect(screen.queryByText(news)).toBeNull());
  }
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
  // The dialog has the way to read it once more. Nobody knows how long that reading is after the try, and somebody
  // else can have made a key of that name by then. So the key that the list has is not told as the one that was made.
  go.Items.mockImplementation(real);
  await user.click(box().getByRole("button", { name: "Try again" }));
  await waitFor(() => expect(box().getByRole("status").textContent).toBe(theirs("tls-signing")));
  expect(box().queryByRole("alert")).toBeNull();
  expect([name().value, create().getAttribute("aria-disabled")]).toEqual(["tls-signing", "false"]);
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await closed();
  expect(screen.getByText(theirs("tls-signing")).closest("p")!.className).toBe("partly");
  expect(screen.queryByText(/was created/)).toBeNull();
  expect(screen.queryByRole("row", { selected: true })).toBeNull();
  expect(go.CreateKey).toHaveBeenCalledOnce();
});

// Go finds the name free a moment before it sends the key, and the list is read at once after its answer. Both
// can take long, and a computer that sleeps meanwhile makes hours of them: time for somebody else to make the key.
test("after no clear answer, a key that the list has is the one that was made only if that list is there within five minutes of when the key was asked for", async () => {
  const user = await open("payments-prod", "db-password");
  await row("signing");
  for (const [called, minutes, made] of [
    ["soon", 4.9, true],
    ["late", 5.1, false],
  ] as const) {
    const real = go.Items.getMockImplementation()!;
    await begin(user, called);
    const arrive = slowly();
    unsure(true);
    await user.click(create());
    await box().findByRole("alert");
    await later(minutes * 60_000);
    await arrive();
    if (made) await closed();
    else await waitFor(() => expect(box().getByRole("status").textContent).toBe(theirs(called)));
    expect(!!screen.queryByText(`The key ${called} was created.`)).toBe(made);
    expect(screen.getByRole("row", { selected: true }).textContent).toContain(made ? called : "soon");
    go.Items.mockImplementation(real);
  }
  // The answer itself can be the late one, with the list there at once after it.
  await user.clear(name());
  await user.type(name(), "later");
  let answer!: () => void;
  go.CreateKey.mockImplementationOnce(async (vault, spec) => {
    await new Promise<void>((resolve) => (answer = resolve));
    contents[vault] = [...contents[vault], item(Kind.Key, spec.name)];
    throw trouble(Reason.Unsure);
  });
  await user.click(create());
  await later(5.1 * 60_000);
  await act(async () => answer());
  await waitFor(() => expect(box().getByRole("status").textContent).toBe(theirs("later")));
  expect(screen.queryByText("The key later was created.")).toBeNull();
});

// While a dialog is open, a screen reader hears nothing from the rest of the window.
test("after no clear answer, what the user has typed since stays, and the dialog says what has come of the key", async () => {
  const user = await open("payments-prod", "db-password");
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
  expect(box().getByRole("status").textContent).toBe("The key tls-signing was created.");
  expect(create().getAttribute("aria-disabled")).toBe("false");
  // The vault says so as well, for when the dialog is closed, and what is open behind it stays.
  const behind = screen.getAllByText("The key tls-signing was created.").find((line) => !line.closest("dialog"))!;
  expect(behind.closest("[role=status]")).toBeTruthy();
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
  // What the dialog has said of that key is not about the next one.
  go.CreateKey.mockResolvedValueOnce(null);
  await user.click(create());
  await waitFor(() => expect(create().getAttribute("aria-disabled")).toBe("false"));
  expect(box().getByRole("status").textContent).toBe("");
});

// Closing the dialog changes nothing about what Azure may have done.
test("after no clear answer, the key is not asked for from another dialog either, and the vault says what has come of it", async () => {
  const user = await open("payments-prod", "db-password");
  for (const made of [true, false]) {
    const called = made ? "tls-signing" : "tls-wrapping";
    const real = go.Items.getMockImplementation()!;
    await begin(user, called);
    const arrive = slowly();
    go.CreateKey.mockClear();
    unsure(made);
    await user.click(create());
    await box().findByRole("alert");
    // With the button, or as Escape does.
    if (made) await user.click(box().getByRole("button", { name: "Cancel" }));
    else expect(escape()).toBe(true);
    await closed();
    const line = screen.getByText(`The key ${called} may have been created. Strongroom reads the vault again to see whether it is there.`).closest("p")!;
    expect([line.className, !!line.closest("[role=status]")]).toEqual(["partly", true]);
    await begin(user, called);
    expect(create().getAttribute("aria-disabled")).toBe("true");
    expect(box().getByRole("status").textContent).toBe("Reading the vault again, to see whether it has this key…"); // this dialog has no alert that says so
    await user.click(create());
    await user.click(box().getByRole("button", { name: "Cancel" }));
    await closed();
    expect(go.CreateKey).toHaveBeenCalledOnce();
    await arrive();
    const outcome = await screen.findByText(made ? "The key tls-signing was created." : "The vault was read again, and it lists no key called tls-wrapping.");
    expect([outcome.closest("p")!.className, !!outcome.closest("[role=status]")]).toEqual([made ? "partly done" : "partly", true]);
    expect(rows().includes(called)).toBe(made);
    // Whoever has closed the dialog is at something else by now, and stays there.
    expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
    go.Items.mockImplementation(real);
  }
});

// The dialog that is open then has the name in its field, whichever dialog has asked for the key.
test("after no clear answer, another dialog that has the name of the key shows it as the one that was made", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const arrive = slowly();
  unsure(true);
  await user.click(create());
  await box().findByRole("alert");
  await user.click(box().getByRole("button", { name: "Cancel" }));
  await closed();
  await begin(user, "TLS-Signing");
  await arrive();
  await closed();
  expect(screen.getByRole("region", { name: "tls-signing" })).toBeTruthy();
  expect(said("The key tls-signing was created.")).toBeTruthy();
  expect(go.CreateKey).toHaveBeenCalledOnce();
});

// The first key is no more certain for what has come of the second one.
test("after no clear answer, asking for another key leaves the first one in doubt, and each is told", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const arrive = slowly();
  unsure(true);
  await user.click(create());
  await box().findByRole("alert");
  const offered = () => create().getAttribute("aria-disabled") === "false";
  // A no to another key.
  await user.type(name(), "-2");
  go.CreateKey.mockResolvedValueOnce(null);
  await user.click(create());
  await waitFor(() => expect(offered()).toBe(true));
  await user.type(name(), "{Backspace}{Backspace}");
  expect(offered()).toBe(false);
  // No clear answer to another key.
  await user.type(name(), "-3");
  unsure(false);
  await user.click(create());
  await box().findByRole("alert");
  expect(offered()).toBe(false);
  await user.type(name(), "{Backspace}{Backspace}");
  expect(offered()).toBe(false);
  await user.click(create());
  expect(go.CreateKey).toHaveBeenCalledTimes(3);
  await arrive();
  await closed(); // the first one is there, and its name is in the field
  expect(said("The key tls-signing was created.")).toBeTruthy();
  expect(screen.getByRole("region", { name: "tls-signing" })).toBeTruthy();
});

// In a small window the dialog scrolls, and what it says is above its buttons. The alert about the list says why
// "Create" does nothing, and has the only way to read the list again.
test("after no clear answer, what the dialog says about the list comes into view as its first alert does", async () => {
  const shown = revealed();
  const user = await open("payments-prod");
  await begin(user);
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (args[1] === Kind.Key) throw trouble(Reason.Unreachable);
    return real(...args);
  });
  unsure(true);
  await user.click(create());
  await box().findByRole("button", { name: "Try again" });
  expect(shown).toEqual([expect.stringMatching(/^It is not clear whether that worked/), expect.stringMatching(/^No answer from payments-prod/)]);
});

// What the list of keys has said before is about an earlier reading. The one that tells is on its way.
test("after no clear answer, the dialog does not say what an earlier reading of the keys has said", async () => {
  let fails = true;
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (fails && args[1] === Kind.Key) throw trouble(Reason.Throttled);
    return real(...args);
  });
  const user = await open("payments-prod");
  await screen.findByText(/^Keys are missing\./);
  await begin(user);
  fails = false;
  const shown = revealed();
  const arrive = slowly();
  unsure(true);
  await user.click(create());
  await box().findByRole("alert");
  await later(100);
  expect(shown).toEqual([expect.stringMatching(/^It is not clear whether that worked/)]);
  expect(box().getAllByRole("alert")).toHaveLength(1);
  await arrive();
  // The keys could not be read before, so nobody knows whether the vault had the name then, and nothing is opened as made.
  await waitFor(() => expect(box().getByRole("status").textContent).toBe("The vault was read again. It has a key called tls-signing. Strongroom cannot tell whether that is the one that was asked for, because it had no list of the vault's keys before."));
  expect(box().queryByRole("alert")).toBeNull();
  expect(screen.queryByRole("row", { selected: true })).toBeNull();
});

// Azure takes a name in any capitals. Under a name that a key has already, it makes a version of that key.
test("after no clear answer, a key that the vault lists in other capitals than it was asked for is the key that was made", async () => {
  const user = await open("payments-prod");
  await begin(user, "TLS-Signing");
  go.CreateKey.mockImplementationOnce(async (vault) => {
    contents[vault] = [...contents[vault], item(Kind.Key, "tls-signing")];
    throw trouble(Reason.Unsure);
  });
  await user.click(create());
  await closed();
  expect(said("The key tls-signing was created.")).toBeTruthy();
  expect(screen.queryByText(/lists no key called/)).toBeNull();
  expect(screen.getByRole("region", { name: "tls-signing" })).toBeTruthy();
  expect(go.CreateKey).toHaveBeenCalledOnce();
});

// Signing in again takes away what the dialog has said, and has the vault read once more.
test("after no clear answer and a new sign-in, the dialog still says what has come of the key", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (args[1] === Kind.Key) throw trouble(Reason.OtherUser);
    return real(...args);
  });
  unsure(false);
  await user.click(create());
  const change = await box().findByRole("button", { name: "Continue with that account" });
  go.Items.mockImplementation(real);
  await user.click(change);
  await waitFor(() => expect(create().getAttribute("aria-disabled")).toBe("false"));
  await waitFor(() => expect(box().getByRole("status").textContent).toBe("The vault was read again, and it lists no key called tls-signing."));
  expect(box().queryByRole("alert")).toBeNull();
});

// A button of an alert goes away with it. Without a mouse, somebody would be nowhere in the dialog then.
test("when an alert of the key dialog goes away with the button that was pressed, the keyboard is at Create", async () => {
  const user = await open("payments-prod");
  // Whoever is at a field when the alert goes stays there.
  for (const [reason, label, at] of [
    [Reason.Unreachable, "Try again", create],
    [Reason.OtherUser, "Continue with that account", create],
    [Reason.Unreachable, "Try again", name],
  ] as const) {
    await begin(user);
    const real = go.Items.getMockImplementation()!;
    go.Items.mockImplementation(async (...args) => {
      if (args[1] === Kind.Key) throw trouble(reason);
      return real(...args);
    });
    unsure(false);
    await user.click(create());
    const button = await box().findByRole("button", { name: label });
    go.Items.mockImplementation(real);
    const arrive = slowly();
    if (at === create) {
      button.focus();
      await user.keyboard("{Enter}");
    } else {
      name().focus();
      fireEvent.click(button);
    }
    await waitFor(() => expect(box().queryByRole("button", { name: label })).toBeNull());
    await waitFor(() => expect(document.activeElement, label).toBe(at()));
    await arrive();
    await waitFor(() => expect(create().getAttribute("aria-disabled")).toBe("false"));
    expect(document.activeElement, label).toBe(at());
    go.Items.mockImplementation(real);
    await user.click(box().getByRole("button", { name: "Cancel" }));
    await closed();
  }
});

// The alert that said so can be gone: signing in again takes it away, and another dialog has never had it.
test("while a key is in doubt, the dialog says why Create does nothing for its name", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (args[1] === Kind.Key) throw trouble(Reason.OtherUser);
    return real(...args);
  });
  unsure(true);
  await user.click(create());
  const line = () => box().getByRole("status").textContent;
  const off = () => create().getAttribute("aria-disabled") === "true";
  const change = await box().findByRole("button", { name: "Continue with that account" });
  expect([off(), line()]).toEqual([true, "The vault could not be read, so nobody knows whether it has this key."]);
  go.Items.mockImplementation(real);
  const arrive = slowly();
  await user.click(change);
  await waitFor(() => expect(box().queryByRole("alert")).toBeNull());
  expect([off(), line()]).toEqual([true, "Reading the vault again, to see whether it has this key…"]);
  // It is about the key of that name, and about no other.
  await user.type(name(), "-2");
  expect([off(), line()]).toEqual([false, ""]);
  await user.type(name(), "{Backspace}{Backspace}");
  expect([off(), line()]).toEqual([true, "Reading the vault again, to see whether it has this key…"]);
  await arrive();
  // A reading has failed since the try, so the key that the list has now is not told as the one that was made.
  await waitFor(() => expect([off(), line()]).toEqual([false, theirs("tls-signing")]));
  expect(go.CreateKey).toHaveBeenCalledOnce();
});

test("after no clear answer to two keys, the dialog and the vault say what has come of each", async () => {
  const user = await open("payments-prod");
  await begin(user);
  const arrive = slowly();
  unsure(true);
  await user.click(create());
  await box().findByRole("alert");
  await user.type(name(), "-2");
  unsure(false);
  await user.click(create());
  await box().findByRole("alert");
  await arrive();
  await waitFor(() => expect(create().getAttribute("aria-disabled")).toBe("false"));
  // The alert is about the last try, and the line of the dialog about the one before.
  expect(box().getByRole("alert").textContent).toMatch(/^The list has no such key\s*The vault was read again, and it lists no key called tls-signing-2\./);
  expect(box().getByRole("status").textContent).toBe("The key tls-signing was created.");
  // The vault has a line for each, and each line says how it went.
  const lines = [...screen.getByRole("tabpanel").querySelectorAll("[role=status] .partly")].map((p) => [p.textContent, p.className]);
  expect(lines).toEqual([["The key tls-signing was created.", "partly done"], ["The vault was read again, and it lists no key called tls-signing-2.", "partly"]]);
});

// Go asks, in a dialog of the system. It says there what the new version is like, so the page has nothing to ask.
test("a key gets a new version from its details, and the vault says so", async () => {
  const user = await open("payments-prod", "signing");
  await waitFor(() => expect(versions()).toHaveLength(2));
  const answer = waits();
  await user.click(details("signing").getByRole("button", { name: "New version" }));
  expect(go.NewKeyVersion).toHaveBeenCalledExactlyOnceWith("payments-prod", "signing");
  expect(screen.queryByRole("dialog")).toBeNull();
  const asking = details("signing").getByRole("button", { name: "Asking Azure…" });
  expect(asking.getAttribute("aria-disabled")).toBe("true");
  expect(asking.closest("div")!.querySelector("h3")!.textContent).toBe("Versions");
  await user.click(asking);
  expect(go.NewKeyVersion).toHaveBeenCalledOnce(); // once is enough
  expect(go.Versions).toHaveBeenCalledOnce();
  await answer();
  await waitFor(() => expect(versions().map((v) => v.title)).toEqual([newest, "2".repeat(32), "1".repeat(32)]));
  expect(versions().map((v) => v.getAttribute("aria-pressed"))).toEqual(["true", "false", "false"]);
  expect(versions()[0].textContent).toContain("Current");
  expect(said("The key signing has a new version.")).toBeTruthy();
  expect(details("signing").getByRole("button", { name: "New version" }).getAttribute("aria-disabled")).not.toBe("true");
  expect(details("signing").queryByRole("alert")).toBeNull();
});

test("a key gets a new version from its menu as with its button, and once is enough", async () => {
  const user = await open("payments-prod");
  const key = await row("signing");
  const answer = waits();
  await rightClick(user, key);
  await user.click(entry("New version"));
  expect(menu()).toBeNull();
  expect(go.NewKeyVersion).toHaveBeenCalledExactlyOnceWith("payments-prod", "signing");
  // Until Go has an answer, the entry is as the button is.
  await rightClick(user, key);
  expect(entry("Asking Azure…").textContent).toBe(details("signing").getByRole("button", { name: "Asking Azure…" }).textContent);
  expect(entry("Asking Azure…").getAttribute("aria-disabled")).toBe("true");
  await user.click(entry("Asking Azure…"));
  expect(go.NewKeyVersion).toHaveBeenCalledOnce();
  await answer();
  expect(entry("New version").getAttribute("aria-disabled")).not.toBe("true");
  expect(said("The key signing has a new version.")).toBeTruthy();
});

test("after a no, a key is as it was", async () => {
  go.NewKeyVersion.mockResolvedValue(null);
  const user = await open("payments-prod", "signing");
  await waitFor(() => expect(versions()).toHaveLength(2));
  const read = reads();
  await user.click(details("signing").getByRole("button", { name: "New version" }));
  await waitFor(() => expect(go.NewKeyVersion).toHaveBeenCalledOnce());
  expect(details("signing").getByRole("button", { name: "New version" })).toBeTruthy();
  expect(screen.queryByText(/has a new version/)).toBeNull();
  expect(details("signing").queryByRole("alert")).toBeNull();
  expect([reads(), go.Versions.mock.calls.length]).toEqual([read, 1]);
});

// What the details have of a key stays while it is read again. What they have of the version before does not: it
// is not the key of the new one.
test("after a new version, the public key of the version before is not shown as that of the new one", async () => {
  go.KeyDetails.mockResolvedValue({ type: "RSA", operations: ["sign"], publicKey: "the key before" });
  const user = await open("payments-prod", "signing");
  const key = () => details("signing").queryByLabelText<HTMLTextAreaElement>("Public key")?.value;
  await waitFor(() => expect(key()).toBe("the key before"));
  let arrive!: (key: { type: string; operations: string[]; publicKey: string }) => void;
  go.KeyDetails.mockImplementation(() => new Promise((resolve) => (arrive = resolve)) as never);
  await user.click(details("signing").getByRole("button", { name: "New version" }));
  await screen.findByText("The key signing has a new version.");
  await later(200); // the details wait a moment before they read
  expect(key()).toBeUndefined();
  await act(async () => arrive({ type: "RSA", operations: ["sign"], publicKey: "the new key" }));
  expect(key()).toBe("the new key");
  go.KeyDetails.mockImplementation(never as never);
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await later(200);
  expect(key()).toBe("the new key");
});

// Azure takes a name in any capitals, and Go passes on the key as Azure has answered.
test("a new version of a key that comes back in other capitals is the key of the list, once, and its details stay", async () => {
  const user = await open("payments-prod", "signing");
  await waitFor(() => expect(versions()).toHaveLength(2));
  const created = () => details("signing").getByText("Created").closest("div")!.querySelector("dd")!.textContent;
  const before = created();
  go.NewKeyVersion.mockImplementationOnce(async () => item(Kind.Key, "Signing", { version: newest, created: days(0), updated: days(0) }));
  const arrive = lists();
  await user.click(details("signing").getByRole("button", { name: "New version" }));
  await screen.findByText("The key signing has a new version.");
  const called = () => rows().filter((r) => r.toLowerCase() === "signing");
  expect(called()).toEqual(["signing"]);
  expect(created()).not.toBe(before); // it is the key that Go has passed on
  await arrive();
  expect(called()).toEqual(["signing"]);
  expect(screen.getByRole("region", { name: "signing" })).toBeTruthy();
});

test("a key that got no new version says why, by its versions", async () => {
  const user = await open("payments-prod", "signing");
  await waitFor(() => expect(versions()).toHaveLength(2));
  for (const [problem, what, looks] of [
    [trouble(Reason.NoRole), /^You may not change keys here.*Key Vault Crypto Officer/, false],
    // Before it makes a version, Go reads the key.
    [trouble(Reason.NoPolicy), /Ask someone who manages it for the permissions Get and Create for keys\./, false],
    // Go says no before it asks, in its own words, and the key may not be what the window shows.
    [trouble(Reason.Other, { message: "the current version of signing is switched off, and Strongroom cannot make a version like that" }), /^That did not work\s*The current version of signing is switched off, and Strongroom cannot make a version like that$/, true],
    [trouble(Reason.NotFound), /^It is not there any more/, true],
    // Nobody knows how far it got, so the window looks, and sends nothing again.
    [trouble(Reason.Unsure), /^It is not clear whether that worked\s*The key may have a new version by now\. Look at its versions before you try again\./, true],
  ] as const) {
    const read = reads();
    go.NewKeyVersion.mockClear().mockRejectedValueOnce(problem);
    await user.click(details("signing").getByRole("button", { name: "New version" }));
    const alert = await details("signing").findByRole("alert");
    expect(alert.textContent).toMatch(what);
    // Where a secret says why an older version could not become the current one.
    expect(alert.previousElementSibling!.querySelector("h3")!.textContent).toBe("Versions");
    expect(screen.queryByText(/Its details say/)).toBeNull(); // they do, and they are open
    await later(100);
    expect(reads() - read, `${what}`).toBe(looks ? 1 : 0);
    expect(go.NewKeyVersion).toHaveBeenCalledOnce();
  }
  expect(screen.queryByText(/has a new version/)).toBeNull();
  // It is about this key, and about now.
  await user.click(await row("db-password"));
  await user.click(await row("signing"));
  expect(details("signing").queryByRole("alert")).toBeNull();
});

// The key may have a version then that the list in its details does not show. Go cannot tell another version that
// somebody wants from one that was asked for twice.
test("after no clear answer, a key gets no other version until its versions have been read again", async () => {
  const user = await open("payments-prod", "signing");
  await waitFor(() => expect(versions()).toHaveLength(2));
  const button = () => details("signing").getByRole("button", { name: "New version" });
  const why = "Its versions have to be read again first: it may have a new one already.";
  const waiting: (() => void)[] = [];
  const real = go.Versions.getMockImplementation()!;
  go.Versions.mockImplementation(async (...args) => {
    await new Promise<void>((resolve) => waiting.push(resolve));
    return real(...args);
  });
  go.NewKeyVersion.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(button());
  expect((await details("signing").findByRole("alert")).textContent).toMatch(/Look at its versions before you try again\./);
  expect(versions()).toHaveLength(2); // those from before
  expect([button().getAttribute("aria-disabled"), button().title]).toEqual(["true", why]);
  await user.click(button());
  await rightClick(user, await row("signing"));
  expect([entry("New version").getAttribute("aria-disabled"), entry("New version").title]).toEqual(["true", why]);
  await user.click(entry("New version"));
  await user.keyboard("{Escape}");
  // Whoever looks at something else meanwhile has done with what the details said. The key may still have that version.
  await user.click(await row("db-password"));
  await user.click(await row("signing"));
  expect(details("signing").queryByRole("alert")).toBeNull();
  expect([button().getAttribute("aria-disabled"), button().title]).toEqual(["true", why]);
  await user.click(button());
  expect(go.NewKeyVersion).toHaveBeenCalledOnce();
  // Versions that could not be read say nothing about it.
  go.Versions.mockRejectedValueOnce(trouble(Reason.Unreachable));
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  expect((await details("signing").findByRole("alert")).textContent).toMatch(/^No answer from payments-prod/);
  expect(button().getAttribute("aria-disabled")).toBe("true");
  await user.click(details("signing").getByRole("button", { name: "Try again" }));
  await later(200);
  expect(button().getAttribute("aria-disabled")).toBe("true");
  await act(async () => waiting.splice(0).forEach((arrive) => arrive()));
  await waitFor(() => expect(button().getAttribute("aria-disabled")).not.toBe("true"));
  expect(button().title).toBe("");
  await user.click(button());
  expect(go.NewKeyVersion).toHaveBeenCalledTimes(2);
});

// It is about the last thing that was asked for. And a screen reader only says what is new in that line.
test("what the vault has said of a key goes when the next change of one begins", async () => {
  const user = await open("payments-prod", "signing");
  await waitFor(() => expect(versions()).toHaveLength(2));
  const button = (name: string) => details("signing").getByRole("button", { name });
  const line = "The key signing has a new version.";
  await user.click(button("New version"));
  await screen.findByText(line);
  // A second version is said anew.
  const answer = waits();
  await user.click(button("New version"));
  expect(screen.queryByText(line)).toBeNull();
  await answer();
  expect(said(line)).toBeTruthy();
  // What went wrong since is not under a line that says that it worked.
  go.NewKeyVersion.mockRejectedValueOnce(trouble(Reason.NoRole));
  await user.click(button("New version"));
  await details("signing").findByRole("alert");
  expect(screen.queryByText(line)).toBeNull();
  // Nor does it stay while the key is on its way out, or after a no to that.
  await user.click(button("New version"));
  await screen.findByText(line);
  const gone = held(go.DeleteKey);
  await user.click(button("Delete key"));
  expect(screen.queryByText(line)).toBeNull();
  await gone(false);
  expect(screen.queryByText(line)).toBeNull();
});

// The answer can come minutes after the yes.
test("whoever has turned to something else while a key gets its new version stays there", async () => {
  contents["payments-prod"].push(item(Kind.Key, "wrapping"));
  const user = await open("payments-prod", "signing");
  await waitFor(() => expect(versions()).toHaveLength(2));
  // An older version is open, and makes way for the new one. Unless somebody has turned to another one meanwhile.
  for (const [turn, pressed] of [
    [async () => {}, ["true", "false", "false"]],
    [() => user.click(versions()[2]), ["false", "false", "true"]],
  ] as const) {
    await user.click(versions()[1]);
    const answer = waits();
    await user.click(details("signing").getByRole("button", { name: "New version" }));
    await turn();
    await answer();
    await waitFor(() => expect(versions()[0].title).toBe(newest));
    expect(versions().map((v) => v.getAttribute("aria-pressed"))).toEqual(pressed);
  }
  // Another item stays open and selected, with the version that it shows. One change of this kind is on its way at a time.
  const answer = waits();
  await user.click(details("signing").getByRole("button", { name: "New version" }));
  await user.click(await row("wrapping"));
  await user.click(details("wrapping").getByRole("button", { name: "New version" }));
  expect(go.NewKeyVersion).toHaveBeenCalledTimes(3);
  await user.click(await row("db-password"));
  await waitFor(() => expect(versions()).toHaveLength(3));
  await user.click(versions()[1]);
  await answer();
  expect(said("The key signing has a new version.")).toBeTruthy();
  expect(screen.getByRole("region", { name: "db-password" })).toBeTruthy();
  expect(screen.getByRole("row", { selected: true }).textContent).toContain("db-password");
  await later(300);
  expect(versions().map((v) => v.getAttribute("aria-pressed"))).toEqual(["false", "true", "false"]);
});

// The details are drawn anew when their vault comes back from behind another one, and they begin with the version of
// an address if that is how the user came. A key that has got a new version since has shown that one.
test("after a new version, a key is not led back to the version of its address, and nothing else loses its own", async () => {
  const user = start();
  const older = "1".repeat(32);
  const pressed = () => versions().map((v) => v.getAttribute("aria-pressed"));
  const awayAndBack = async () => {
    await user.click(screen.getByRole("button", { name: "web-prod" }));
    await user.click(screen.getByRole("tab", { name: "payments-prod" }));
    await screen.findByRole("group", { name: "Versions" });
    await later(200); // by now the version of an address would be found
  };
  await paste(user, `keys/signing/${older}`);
  await waitFor(() => expect(pressed()).toEqual(["false", "true"]));
  const answer = waits();
  await user.click(details("signing").getByRole("button", { name: "New version" }));
  await answer();
  await waitFor(() => expect(pressed()).toEqual(["true", "false", "false"]));
  await awayAndBack();
  expect(pressed()).toEqual(["true", "false", "false"]);
  // Whoever has followed another address meanwhile stays with its version.
  const next = waits();
  await user.click(details("signing").getByRole("button", { name: "New version" }));
  await paste(user, `secrets/api-token/${older}`);
  await waitFor(() => expect(pressed()).toEqual(["false", "false", "true"]));
  await next();
  expect(said("The key signing has a new version.")).toBeTruthy();
  await awayAndBack();
  expect(pressed()).toEqual(["false", "false", "true"]);
});

// A secret can have the name of a key, and its details have a place for trouble with a version as well.
test("what went wrong with a key's new version is not said of the secret that has its name", async () => {
  contents["payments-prod"].push(item(Kind.Secret, "signing"));
  const user = await open("payments-prod");
  await only(user, "Keys");
  await user.click(await row("signing"));
  let answer!: (e: Error) => void;
  go.NewKeyVersion.mockImplementationOnce(() => new Promise((_, reject) => (answer = reject)) as never);
  await user.click(details("signing").getByRole("button", { name: "New version" }));
  await only(user, "Secrets");
  await user.click(await row("signing"));
  await details("signing").findByRole("button", { name: "Copy value" });
  await act(async () => answer(trouble(Reason.NoRole)));
  await later(100);
  expect(details("signing").queryByRole("alert")).toBeNull();
});

// Azure makes the versions of a certificate's key, and Go refuses before it asks.
// A secret can have the name of a key. Until the vault has been read again, the window shows the key as Azure has
// just saved it, in the list of the keys.
test("a key that got a new version takes its own place in the list, and not that of the secret that has its name", async () => {
  contents["payments-prod"].push(item(Kind.Secret, "signing"));
  const user = await open("payments-prod");
  await only(user, "Keys");
  await user.click(await row("signing"));
  const button = await details("signing").findByRole("button", { name: "New version" });
  lists(); // none of them comes again
  await user.click(button);
  await screen.findByText("The key signing has a new version.");
  expect(named("signing")).toBe(1);
  await only(user, "Secrets");
  expect(named("signing")).toBe(1);
  await only(user, "All");
  expect(named("signing")).toBe(2);
});

test("the key of a certificate, a certificate and a secret are offered no new version of this kind", async () => {
  contents["payments-prod"] = [item(Kind.Key, "left-behind", { managed: true }), item(Kind.Certificate, "pay"), item(Kind.Secret, "db-password")];
  const user = await open("payments-prod");
  for (const called of ["left-behind", "pay"]) {
    await user.click(await row(called));
    await waitFor(() => expect(versions()).toHaveLength(2));
    expect(details(called).queryByRole("button", { name: "New version" }), called).toBeNull();
    await rightClick(user, await row(called));
    expect(within(menu()!).queryByRole("menuitem", { name: "New version" }), called).toBeNull();
    await user.keyboard("{Escape}");
  }
  // A secret has a dialog of the page for it.
  await user.click(await row("db-password"));
  await user.click(await details("db-password").findByRole("button", { name: "New version" }));
  expect(screen.getByRole("dialog", { name: "New version of db-password" })).toBeTruthy();
  expect(go.NewKeyVersion).not.toHaveBeenCalled();
});

// Go asks, in a dialog of the system, and says there what stops working. The page only names the key.
test("a deleted key leaves the list, and the vault says how to get it back", async () => {
  const user = await open("payments-prod", "signing");
  const answer = held(go.DeleteKey);
  const button = await details("signing").findByRole("button", { name: "Delete key" });
  expect(button.className).toBe("delete");
  await user.click(button);
  expect(screen.queryByRole("dialog")).toBeNull();
  await user.click(details("signing").getByRole("button", { name: "Asking Azure…" })); // once is enough
  expect(go.DeleteKey).toHaveBeenCalledExactlyOnceWith("payments-prod", "signing");
  const read = reads();
  go.Items.mockImplementation(never); // it does not take the whole list to see that
  await answer(true);
  expect(rows()).not.toContain("signing");
  expect(rows()).toHaveLength(4);
  expect(screen.queryByRole("region", { name: "signing" })).toBeNull();
  expect(reads()).toBe(read + 1);
  const notice = screen.getByText("The key signing was deleted. For a while it can be brought back.").closest("p")!;
  expect(notice.closest("[role=status]")).toBeTruthy();
  await user.click(within(notice).getByRole("button", { name: "Deleted items" }));
  expect(screen.getByRole("dialog", { name: "Deleted items in payments-prod" })).toBeTruthy();
  expect(go.DeleteSecret).not.toHaveBeenCalled();
  expect(go.DeleteCertificate).not.toHaveBeenCalled();
});

// Azure deletes the key and the secret of a certificate with it. The list hides them while their certificate is
// there. The three lists come one by one, so they would show up for a moment once it is gone.
test("a deleted certificate leaves the list with its key and its secret, and the vault says so", async () => {
  contents["payments-prod"].push(item(Kind.Key, "pay", { managed: true }), item(Kind.Secret, "pay", { managed: true }));
  const user = await open("payments-prod", "pay");
  await waitFor(() => expect(rows()).toHaveLength(5));
  const answer = held(go.DeleteCertificate);
  const button = await details("pay").findByRole("button", { name: "Delete certificate" });
  expect(button.className).toBe("delete");
  await user.click(button);
  await user.click(details("pay").getByRole("button", { name: "Asking Azure…" }));
  expect(go.DeleteCertificate).toHaveBeenCalledExactlyOnceWith("payments-prod", "pay");
  // Only the certificates are read again in time.
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation((...args) => (args[1] === Kind.Certificate ? real(...args) : never()));
  contents["payments-prod"] = contents["payments-prod"].filter((i) => i.kind !== Kind.Certificate);
  await answer(true);
  await waitFor(() => expect(screen.getByRole("button", { name: /^Certificates/ }).textContent).toBe("Certificates 0"));
  expect(named("pay")).toBe(0);
  expect(rows()).toHaveLength(4);
  expect(screen.queryByRole("region", { name: "pay" })).toBeNull();
  const notice = screen.getByText("The certificate pay was deleted, with its key and its secret. For a while it can be brought back.").closest("p")!;
  expect(notice.closest("[role=status]")).toBeTruthy();
  await user.click(within(notice).getByRole("button", { name: "Deleted items" }));
  expect(screen.getByRole("dialog", { name: "Deleted items in payments-prod" })).toBeTruthy();
  expect(go.DeleteKey).not.toHaveBeenCalled();
  expect(go.DeleteSecret).not.toHaveBeenCalled();
});

test("a key and a certificate are deleted from their menus as with their buttons", async () => {
  const user = await open("payments-prod");
  for (const [called, label, call] of [
    ["signing", "Delete key", go.DeleteKey],
    ["pay", "Delete certificate", go.DeleteCertificate],
  ] as const) {
    const answer = held(call);
    await rightClick(user, await row(called));
    expect(entries().at(-1)).toBe(label);
    expect(entry(label).className).toBe("danger");
    await user.click(entry(label));
    expect(menu()).toBeNull();
    expect(call).toHaveBeenCalledExactlyOnceWith("payments-prod", called);
    await rightClick(user, await row(called));
    expect(entries().at(-1)).toBe("Asking Azure…");
    expect(entry("Asking Azure…").getAttribute("aria-disabled")).toBe("true");
    await user.click(entry("Asking Azure…"));
    expect(call).toHaveBeenCalledOnce();
    await user.keyboard("{Escape}");
    await answer(true);
    await waitFor(() => expect(rows()).not.toContain(called));
  }
  expect(rows()).toHaveLength(3);
});

// A key, a secret and a certificate can have the same name.
test("deleting a key leaves the secret that has its name where it is, with its details", async () => {
  contents["payments-prod"].push(item(Kind.Key, "tls"), item(Kind.Secret, "tls"));
  const user = await open("payments-prod");
  for (const [answered, left] of [
    [trouble(Reason.NoRole), 2],
    [true, 1],
  ] as const) {
    await only(user, "Keys");
    await user.click(await row("tls"));
    const answer = held(go.DeleteKey);
    await user.click(await details("tls").findByRole("button", { name: "Delete key" }));
    // Meanwhile the user looks at the secret. That one is not on its way out. Its deletion waits for the one of the
    // key, as that of any other item does, and says so.
    await only(user, "Secrets");
    await user.click(await row("tls"));
    const secret = await details("tls").findByRole("button", { name: "Delete secret" });
    expect([secret.getAttribute("aria-disabled"), secret.title]).toEqual(["true", "Strongroom is deleting the key tls. This has to wait until that is done."]);
    expect(details("tls").queryByRole("button", { name: "Asking Azure…" })).toBeNull();
    await only(user, "All");
    expect(named("tls")).toBe(2);
    go.Items.mockImplementation(never);
    await answer(answered);
    await later(100);
    expect(named("tls")).toBe(left);
    expect(details("tls").getByRole("button", { name: "Copy value" })).toBeTruthy();
    expect(details("tls").getByRole("button", { name: "Delete secret" })).toBeTruthy();
    expect(details("tls").queryByRole("alert")).toBeNull(); // nor does it hear what went wrong with the key
    expect(screen.getByRole("row", { selected: true }).textContent).toContain("tls");
  }
  expect(said("The key tls was deleted. For a while it can be brought back.")).toBeTruthy();
  expect(go.DeleteKey.mock.calls).toEqual([["payments-prod", "tls"], ["payments-prod", "tls"]]);
  expect(go.DeleteSecret).not.toHaveBeenCalled();
});

// The address of the secret is still what the window was asked for.
test("deleting a key does not close the secret of its name that an address has led to", async () => {
  contents["payments-prod"].push(item(Kind.Key, "tls"), item(Kind.Secret, "tls"));
  const user = await open("payments-prod");
  await only(user, "Keys");
  await user.click(await row("tls"));
  const answer = held(go.DeleteKey);
  await user.click(await details("tls").findByRole("button", { name: "Delete key" }));
  await paste(user, "secrets/tls");
  await details("tls").findByRole("button", { name: "Copy value" });
  await answer(true);
  await waitFor(() => expect(named("tls")).toBe(1));
  await later(100);
  expect(details("tls").getByRole("button", { name: "Copy value" })).toBeTruthy();
  expect(screen.queryByText(/There is no/)).toBeNull();
});

// Its address is still what the window was asked for. The address of a certificate's key leads to the certificate.
test("a key and a certificate that were opened by an address are not missed once they are deleted", async () => {
  contents["payments-prod"].push(item(Kind.Key, "pay", { managed: true }), item(Kind.Secret, "pay", { managed: true }));
  const user = start();
  for (const [path, called, label, left] of [
    ["keys/signing", "signing", "Delete key", 4],
    ["keys/pay", "pay", "Delete certificate", 3],
  ] as const) {
    await paste(user, path);
    await user.click(await details(called).findByRole("button", { name: label }));
    await waitFor(() => expect(rows()).toHaveLength(left));
    expect(screen.getByText(new RegExp(`${called} was deleted`))).toBeTruthy();
    await later(100);
    expect(screen.queryByText(/There is no/)).toBeNull();
    expect(screen.queryByRole("region")).toBeNull();
  }
});

test("a key and a certificate that were not deleted stay, and say why where a secret does", async () => {
  const user = await open("payments-prod");
  // Before it deletes, Go lists the versions of the thing, and reads a certificate itself as well.
  for (const [called, label, call, kind, officer, permissions] of [
    ["signing", "Delete key", go.DeleteKey, "key", "Key Vault Crypto Officer", "List and Delete"],
    ["pay", "Delete certificate", go.DeleteCertificate, "certificate", "Key Vault Certificates Officer", "List, Get and Delete"],
  ] as const) {
    await user.click(await row(called));
    await waitFor(() => expect(go.Versions.mock.calls.some(([, , of]) => of === called)).toBe(true)); // its details have read them
    const button = () => details(called).findByRole("button", { name: label });
    call.mockResolvedValueOnce(false); // a no
    await user.click(await button());
    expect(await button()).toBeTruthy();
    expect(details(called).queryByRole("alert")).toBeNull();
    for (const [problem, text, looks] of [
      [trouble(Reason.NoRole), new RegExp(`^You may not change ${kind}s here.*${officer}`), false],
      [trouble(Reason.NoPolicy), new RegExp(`Ask someone who manages it for the permissions ${permissions} for ${kind}s\\.`), false],
      // Go looks once more before it deletes, and says in its own words what it has found. The window shows what
      // was before, so it reads the vault again: nobody can look once more at what is not shown.
      [trouble(Reason.Other, { message: `${called} has changed meanwhile, so it was not deleted. Look at it once more` }), new RegExp(`^That did not work\\s*${called} has changed meanwhile, so it was not deleted\\. Look at it once more$`), true],
      [trouble(Reason.NotFound), /^It is not there any more\s*Somebody may have deleted it\./, true],
      // Nobody knows how far it got, so the window looks, and sends nothing again.
      [trouble(Reason.Unsure), new RegExp(`^It is not clear whether that worked\\s*The ${kind} may be gone\\. If it is still in the list in a minute, try again\\.`), true],
    ] as const) {
      const read = reads();
      const looked = go.Versions.mock.calls.length;
      call.mockClear().mockRejectedValueOnce(problem);
      await user.click(await button());
      const alert = await details(called).findByRole("alert");
      expect(alert.textContent).toMatch(text);
      expect(alert.previousElementSibling!.textContent).toBe(label); // under its button
      expect(screen.queryByText(/Its details say/)).toBeNull(); // they do, and they are open
      await later(200); // the details wait a moment before they read
      expect([reads() - read, go.Versions.mock.calls.length - looked], `${text}`).toEqual(looks ? [1, 1] : [0, 0]); // the list, and the versions in the details
      expect(call).toHaveBeenCalledOnce();
    }
    expect(rows()).toHaveLength(5);
    expect(screen.queryByText(/was deleted/)).toBeNull();
    // It is about this one, and about now.
    await user.click(await row("db-password"));
    await user.click(await row(called));
    expect(details(called).queryByRole("alert")).toBeNull();
  }
});

// It can have worked all the same.
test("a deletion of a key without a clear answer shows what the vault has then", async () => {
  const user = await open("payments-prod", "signing");
  go.DeleteKey.mockImplementationOnce(async (vault) => {
    contents[vault] = contents[vault].filter((i) => i.name !== "signing");
    throw trouble(Reason.Unsure, { intercepted: true });
  });
  await user.click(await details("signing").findByRole("button", { name: "Delete key" }));
  await waitFor(() => expect(rows()).not.toContain("signing"));
  expect(go.DeleteKey).toHaveBeenCalledOnce();
});

// Its row leaves the list with the next reading, and with it the details that have said so.
test("what is not there any more when it is to be deleted or to get a new version leaves the list, and the vault says so", async () => {
  contents["payments-prod"].push(item(Kind.Key, "wrapping"));
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(6));
  const arrive = lists();
  for (const [called, label, call, said] of [
    ["signing", "New version", go.NewKeyVersion, "The key signing is not there any more. Somebody may have deleted it."],
    ["wrapping", "Delete key", go.DeleteKey, "The key wrapping is not there any more. Somebody may have deleted it."],
    ["pay", "Delete certificate", go.DeleteCertificate, "The certificate pay is not there any more. Somebody may have deleted it."],
    ["db-password", "Delete secret", go.DeleteSecret, "db-password is not there any more. Somebody may have deleted it."],
  ] as const) {
    await user.click(await row(called));
    call.mockImplementationOnce(async (vault: string) => {
      contents[vault] = contents[vault].filter((i) => i.name !== called);
      throw trouble(Reason.NotFound);
    });
    await user.click(await details(called).findByRole("button", { name: label }));
    expect((await details(called).findByRole("alert")).textContent).toMatch(/^It is not there any more/);
    const line = () => screen.getByText(said).closest("p")!;
    expect(line().closest("[role=status]")).toBeTruthy();
    await arrive();
    expect(rows()).not.toContain(called);
    expect(screen.queryByRole("region", { name: called })).toBeNull();
    expect([line().className, line().querySelector("svg") !== null], said).toEqual(["partly", true]); // not as what has worked
    expect(within(line()).queryByRole("button")).toBeNull();
  }
  expect(screen.queryByText(/was deleted|has a new version/)).toBeNull();
});

/** lists holds every list of the vault back from now on, until what it returns is called for its kind, or for all. That waits until the vault has asked for one. */
const lists = () => {
  const waiting: Record<string, (() => void)[]> = { [Kind.Secret]: [], [Kind.Key]: [], [Kind.Certificate]: [] };
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    await new Promise<void>((resolve) => waiting[args[1]].push(resolve));
    return real(...args);
  });
  return async (...kinds: Kind[]) => {
    const asked = kinds.length ? kinds : [Kind.Secret, Kind.Key, Kind.Certificate];
    await waitFor(() => expect(asked.flatMap((k) => waiting[k])).not.toEqual([])); // the vault has asked for one by then
    await act(async () => asked.forEach((k) => waiting[k].splice(0).forEach((arrive) => arrive())));
  };
};
/** vanishes has Go say once that nobody knows whether Azure has deleted the thing. The made-up vault has deleted it. */
const vanishes = (call: typeof go.DeleteKey, called: string) =>
  call.mockImplementationOnce(async (vault) => {
    contents[vault] = contents[vault].filter((i) => i.name !== called);
    throw trouble(Reason.Unsure);
  });

// Its row goes then, and with it the details that have said that nobody knows.
test("a deletion without a clear answer that has worked is told by the vault as one with a yes is", async () => {
  contents["payments-prod"].push(item(Kind.Key, "pay", { managed: true }), item(Kind.Secret, "pay", { managed: true }));
  const user = await open("payments-prod");
  await waitFor(() => expect(rows()).toHaveLength(5));
  const arrive = lists();
  for (const [called, label, call, kind, said] of [
    ["signing", "Delete key", go.DeleteKey, Kind.Key, "The key signing was deleted. For a while it can be brought back."],
    ["pay", "Delete certificate", go.DeleteCertificate, Kind.Certificate, "The certificate pay was deleted, with its key and its secret. For a while it can be brought back."],
    ["db-password", "Delete secret", go.DeleteSecret, Kind.Secret, "db-password was deleted. For a while it can be brought back."],
  ] as const) {
    await user.click(await row(called));
    vanishes(call, called);
    const read = go.Items.mock.calls.length;
    await user.click(await details(called).findByRole("button", { name: label }));
    expect((await details(called).findByRole("alert")).textContent).toMatch(/^It is not clear whether that worked/);
    expect(screen.queryByText(/was deleted/)).toBeNull(); // only the vault can tell
    // The list of its kind is enough. Those of the key and the secret of a certificate come later, and still have them.
    await arrive(kind);
    expect(rows()).not.toContain(called);
    expect(screen.queryByRole("region", { name: called })).toBeNull();
    const notice = screen.getByText(said).closest("p")!;
    expect(notice.closest("[role=status]")).toBeTruthy();
    expect(notice.className).toBe("partly done");
    expect(within(notice).getByRole("button", { name: "Deleted items" })).toBeTruthy();
    // What was deleted is taken out of the lists, and they are read once more.
    await waitFor(() => expect(go.Items.mock.calls.length).toBe(read + 6));
    await arrive();
    expect(rows()).not.toContain(called);
    expect(call).toHaveBeenCalledOnce();
  }
  expect(rows()).toEqual(["api-token", "old-token Disabled"]);
});

test("a deletion without a clear answer stays in doubt until the vault has been read, and the vault says what has come of it", async () => {
  const user = await open("payments-prod", "signing");
  let fails = false;
  const real = go.Items.getMockImplementation()!;
  go.Items.mockImplementation(async (...args) => {
    if (fails && args[1] === Kind.Secret) throw trouble(Reason.Unreachable);
    return real(...args);
  });
  const arrive = lists();
  const deleted = (called: string) => screen.queryByText(`${called} was deleted. For a while it can be brought back.`);
  const unclear = (called: string) => details(called).queryByRole("alert")?.textContent?.startsWith("It is not clear whether that worked");
  // Whoever turns to something else before the vault is read finds the doubt where it was, and hears what has come of it.
  vanishes(go.DeleteKey, "signing");
  await user.click(await details("signing").findByRole("button", { name: "Delete key" }));
  await waitFor(() => expect(unclear("signing")).toBe(true));
  await user.click(await row("api-token"));
  await user.click(await row("signing"));
  expect(unclear("signing")).toBe(true);
  await user.click(await row("api-token"));
  expect(deleted("The key signing")).toBeNull();
  await arrive();
  expect(deleted("The key signing")).toBeTruthy();
  expect(screen.getByRole("region", { name: "api-token" })).toBeTruthy();
  await arrive();
  // A reading that fails says nothing about it: what it has of the list is not all.
  await user.click(await row("db-password"));
  vanishes(go.DeleteSecret, "db-password");
  fails = true;
  await user.click(await details("db-password").findByRole("button", { name: "Delete secret" }));
  await arrive();
  await screen.findByText(/^Secrets are missing\./);
  expect(deleted("db-password")).toBeNull();
  fails = false;
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await arrive();
  expect(deleted("db-password")).toBeTruthy();
  await arrive();
  // Azure can list for a moment what it has deleted. Its details go on saying that nobody knows, and a later reading tells.
  await user.click(await row("old-token"));
  go.DeleteSecret.mockRejectedValueOnce(trouble(Reason.Unsure));
  await user.click(await details("old-token").findByRole("button", { name: "Delete secret" }));
  await waitFor(() => expect(unclear("old-token")).toBe(true));
  await arrive();
  expect([unclear("old-token"), deleted("old-token")]).toEqual([true, null]);
  contents["payments-prod"] = contents["payments-prod"].filter((i) => i.name !== "old-token");
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await arrive();
  expect(deleted("old-token")).toBeTruthy();
  await arrive();
  // What Azure has refused to delete, and somebody else has deleted since, is not what this window has deleted.
  await user.click(await row("api-token"));
  go.DeleteSecret.mockRejectedValueOnce(trouble(Reason.NoRole));
  await user.click(await details("api-token").findByRole("button", { name: "Delete secret" }));
  await details("api-token").findByRole("alert");
  contents["payments-prod"] = contents["payments-prod"].filter((i) => i.name !== "api-token");
  await user.click(screen.getByRole("button", { name: "Refresh" }));
  await arrive();
  await waitFor(() => expect(rows()).not.toContain("api-token"));
  expect(screen.queryByText(/was deleted/)).toBeNull();
});

// To Azure a name is the same one in any capitals, and the list has it as Azure spells it.
test("a deletion without a clear answer is not told as made while the list has the thing in other capitals", async () => {
  const user = await open("payments-prod", "signing");
  go.DeleteKey.mockImplementationOnce(async (vault, called) => {
    contents[vault] = contents[vault].map((i) => (i.name === called ? { ...i, name: "Signing" } : i));
    throw trouble(Reason.Unsure);
  });
  await user.click(await details("signing").findByRole("button", { name: "Delete key" }));
  await waitFor(() => expect(rows()).toContain("Signing"));
  await later(100);
  expect(screen.queryByText(/was deleted/)).toBeNull();
});

// The answer can come minutes after the yes. The details of the item say what went wrong, and they are not open then.
test("what goes wrong with a new version or a deletion while something else is open is said in the vault, and then by the item", async () => {
  const user = await open("payments-prod");
  for (const [called, label, call, problem, said, why] of [
    ["signing", "New version", go.NewKeyVersion, trouble(Reason.Unsure), "It is not clear whether the key signing got a new version: it may have one. Its details say more.", /The key may have a new version by now/],
    ["signing", "New version", go.NewKeyVersion, trouble(Reason.NoRole), "The key signing got no new version. Its details say why.", /^You may not change keys here/],
    ["signing", "Delete key", go.DeleteKey, trouble(Reason.Unsure), "It is not clear whether the key signing was deleted: it may be gone. Its details say more.", /The key may be gone/],
    ["signing", "Delete key", go.DeleteKey, trouble(Reason.NotFound), "The key signing is not there any more. Somebody may have deleted it.", /^It is not there any more/],
    ["pay", "Delete certificate", go.DeleteCertificate, trouble(Reason.NoRole), "The certificate pay was not deleted. Its details say why.", /^You may not change certificates here/],
    ["db-password", "Delete secret", go.DeleteSecret, trouble(Reason.Throttled), "db-password was not deleted. Its details say why.", /^Azure asks you to slow down/],
  ] as const) {
    let answer!: (e: Error) => void;
    call.mockImplementationOnce(() => new Promise((_, reject) => (answer = reject)) as never);
    await user.click(await row(called));
    const button = await details(called).findByRole("button", { name: label });
    await waitFor(() => expect(button.getAttribute("aria-disabled")).not.toBe("true")); // after no clear answer, its versions are read first
    await user.click(button);
    await user.click(await row("api-token"));
    await act(async () => answer(problem));
    const line = screen.getByText(said).closest("p")!;
    expect(line.closest("[role=status]")).toBeTruthy();
    expect([line.className, line.querySelector("svg") !== null], said).toEqual(["partly", true]); // not as what has worked
    expect(screen.getByRole("region", { name: "api-token" })).toBeTruthy();
    // The details say it to whoever opens them then, as to somebody who has stayed.
    await user.click(await row(called));
    expect((await details(called).findByRole("alert")).textContent).toMatch(why);
    expect(screen.queryByText(said)).toBeNull();
    // It is about now: whoever has seen it there and turns away has done with it.
    await user.click(await row("api-token"));
    await user.click(await row(called));
    expect(details(called).queryByRole("alert")).toBeNull();
  }
});

// What Go refuses comes with its reason, and has changed nothing. A crash in Go comes without one, and nobody knows
// how far the change had come by then.
test("what goes wrong without a word of Go's is no clear answer to a new key, a new version or a deletion", async () => {
  const crash = () => new Error("runtime error: index out of range");
  const user = await open("payments-prod", "signing");
  await waitFor(() => expect(versions()).toHaveLength(2));
  let read = reads();
  go.NewKeyVersion.mockRejectedValueOnce(crash());
  await user.click(details("signing").getByRole("button", { name: "New version" }));
  expect((await details("signing").findByRole("alert")).textContent).toMatch(/^It is not clear whether that worked\s*The key may have a new version by now\. Look at its versions before you try again\.\s*Details\s*runtime error: index out of range$/);
  expect(details("signing").getByRole("button", { name: "New version" }).getAttribute("aria-disabled")).toBe("true"); // until its versions are read
  await waitFor(() => expect(reads()).toBe(read + 1));
  for (const [called, label, call, may] of [
    ["signing", "Delete key", go.DeleteKey, "The key may be gone"],
    ["pay", "Delete certificate", go.DeleteCertificate, "The certificate may be gone"],
    ["db-password", "Delete secret", go.DeleteSecret, "The secret may be gone"],
  ] as const) {
    await user.click(await row(called));
    read = reads();
    call.mockRejectedValueOnce(crash());
    await user.click(await details(called).findByRole("button", { name: label }));
    expect((await details(called).findByRole("alert")).textContent).toMatch(new RegExp(`^It is not clear whether that worked\\s*${may}\\..*runtime error: index out of range$`));
    await waitFor(() => expect(reads()).toBe(read + 1));
  }
  await begin(user);
  read = reads();
  go.CreateKey.mockRejectedValueOnce(crash());
  const arrive = slowly();
  await user.click(create());
  expect((await box().findByRole("alert")).textContent).toMatch(/^It is not clear whether that worked\s*The key may have been created\. Strongroom reads the vault again to see whether it is there\.\s*Details\s*runtime error: index out of range$/);
  expect(create().getAttribute("aria-disabled")).toBe("true");
  await waitFor(() => expect(reads()).toBe(read + 1));
  await arrive();
  await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/^The list has no such key/));
});

// Go begins what it says with a small letter, or with the name of the vault or of the thing that it is about.
test("what Go says about a key or a certificate begins with a name as it is spelled, and with a capital letter otherwise", async () => {
  const user = await open("payments-prod");
  for (const [called, label, call, message, said] of [
    ["signing", "New version", go.NewKeyVersion, "signing is a key of a kind that Strongroom does not make, such as one in an HSM, so it gets no new version here", ""],
    ["signing", "Delete key", go.DeleteKey, "payments-prod does not keep what is deleted, so signing would be gone for good", ""],
    ["pay", "Delete certificate", go.DeleteCertificate, "pay has changed meanwhile, so it was not deleted. Look at it once more", ""],
    // A word that only begins as the name does is no name.
    ["pay", "Delete certificate", go.DeleteCertificate, "payments are not what this is about", "Payments are not what this is about"],
    ["signing", "Delete key", go.DeleteKey, "the vault has no such key", "The vault has no such key"],
  ] as const) {
    await user.click(await row(called));
    call.mockRejectedValueOnce(trouble(Reason.Other, { message }));
    await user.click(await details(called).findByRole("button", { name: label }));
    const alert = await details(called).findByRole("alert");
    expect(alert.textContent).toBe(`That did not work${said || message}`);
    expect(within(alert).queryByText("Details")).toBeNull(); // it has said all of it
    await user.click(await row("api-token")); // which takes it away
  }
});

// The answer can take minutes. A button that does nothing until then does not look as if it worked.
test("while a deletion or a new version is on its way, the buttons and the entries of other items say what they wait for", async () => {
  contents["payments-prod"].push(item(Kind.Key, "wrapping"));
  const user = await open("payments-prod", "signing");
  const state = (of: HTMLElement) => [of.getAttribute("aria-disabled") === "true", of.title];
  const both = async (called: string, label: string) => {
    await user.click(await row(called));
    const button = await details(called).findByRole("button", { name: label });
    await rightClick(user, await row(called));
    const answer = [state(button), state(entry(label))];
    await user.click(entry(label));
    await user.keyboard("{Escape}");
    await user.click(button);
    return answer;
  };
  const gone = held(go.DeleteKey);
  await user.click(await details("signing").findByRole("button", { name: "Delete key" }));
  const deleting = [true, "Strongroom is deleting the key signing. This has to wait until that is done."];
  for (const [called, label] of [
    ["wrapping", "Delete key"],
    ["pay", "Delete certificate"],
    ["db-password", "Delete secret"],
  ]) {
    expect(await both(called, label), called).toEqual([deleting, deleting]);
  }
  expect([go.DeleteKey.mock.calls.length, go.DeleteCertificate.mock.calls.length, go.DeleteSecret.mock.calls.length]).toEqual([1, 0, 0]);
  // The key that is on its way out says so itself, and a deletion keeps no other key from a new version.
  await user.click(await row("signing"));
  expect(state(details("signing").getByRole("button", { name: "Asking Azure…" }))).toEqual([true, ""]);
  go.NewKeyVersion.mockResolvedValueOnce(null);
  expect(await both("wrapping", "New version")).toEqual([[false, ""], [false, ""]]);
  expect(go.NewKeyVersion).toHaveBeenCalledOnce();
  // A deletion that went wrong is not on its way any more. Its answer comes while another key is open, so it stays with its own.
  await user.click(await row("wrapping"));
  await gone(trouble(Reason.Throttled));
  go.DeleteKey.mockResolvedValueOnce(false);
  expect(await both("wrapping", "Delete key")).toEqual([[false, ""], [false, ""]]);
  // The other way round. A secret gets its versions from a dialog of the page, which waits for nothing.
  go.NewKeyVersion.mockClear();
  go.DeleteKey.mockClear();
  let refuse!: (problem: Error) => void;
  go.NewKeyVersion.mockImplementationOnce(() => new Promise((_, reject) => (refuse = reject)) as never);
  await user.click(await row("signing"));
  await user.click(details("signing").getByRole("button", { name: "New version" }));
  expect(state(details("signing").getByRole("button", { name: "Asking Azure…" }))).toEqual([true, ""]);
  const making = [true, "Strongroom is making a new version of the key signing. This has to wait until that is done."];
  expect(await both("wrapping", "New version")).toEqual([making, making]);
  expect(go.NewKeyVersion).toHaveBeenCalledOnce();
  go.DeleteKey.mockResolvedValueOnce(false);
  expect(await both("wrapping", "Delete key")).toEqual([[false, ""], [false, ""]]);
  expect(go.DeleteKey).toHaveBeenCalledOnce();
  await user.click(await row("wrapping"));
  await act(async () => refuse(trouble(Reason.Throttled)));
  go.NewKeyVersion.mockResolvedValueOnce(null);
  expect(await both("wrapping", "New version")).toEqual([[false, ""], [false, ""]]);
});

// Return says no to the question of the system, so a key that is held would bring that question back again and
// again. After a yes it would ask for the next version.
test("Enter that is held on a button of the details asks once", async () => {
  const user = await open("payments-prod");
  // What a browser makes of Enter on a button: it presses it, unless the page has taken the key.
  const enter = (repeat = false) => fireEvent.keyDown(document.activeElement!, { key: "Enter", repeat }) && fireEvent.click(document.activeElement!);
  for (const [called, label, call, no] of [
    ["signing", "New version", go.NewKeyVersion, true],
    ["signing", "New version", go.NewKeyVersion, false],
    ["signing", "Delete key", go.DeleteKey, true],
    ["pay", "Delete certificate", go.DeleteCertificate, true],
    ["db-password", "Delete secret", go.DeleteSecret, true],
    ["db-password", "Make current", go.MakeCurrent, true],
  ] as const) {
    await user.click(await row(called));
    await waitFor(() => expect(versions()).toHaveLength(2));
    if (label === "Make current") await user.click(versions()[1]);
    call.mockClear();
    if (no) (call as typeof go.DeleteKey).mockResolvedValue((label.startsWith("Delete") ? false : null) as never);
    details(called).getByRole("button", { name: label }).focus();
    enter();
    for (let i = 0; i < 5; i++) {
      await later(50); // by now there is an answer
      enter(true);
    }
    expect(call, label).toHaveBeenCalledOnce();
    enter(); // let go, and pressed anew
    await later(50);
    expect(call, label).toHaveBeenCalledTimes(2);
  }
});

// Go has one question at a time, and a key that is on its way out gets no version.
test("one change of a key is on its way at a time, and one deletion in a vault", async () => {
  const user = await open("payments-prod", "signing");
  const button = (name: string) => details("signing").getByRole("button", { name });
  const off = (name: string) => button(name).getAttribute("aria-disabled") === "true";
  let made!: (key: null) => void;
  go.NewKeyVersion.mockImplementationOnce(() => new Promise((resolve) => (made = resolve)) as never);
  await user.click(button("New version"));
  expect(off("Delete key")).toBe(true);
  await user.click(button("Delete key"));
  await rightClick(user, await row("signing"));
  expect(entries()).toEqual(["Copy name", "Copy address", "Asking Azure…", "Open in the Azure portal", "Delete key"]);
  expect(entry("Delete key").getAttribute("aria-disabled")).toBe("true");
  await user.click(entry("Delete key"));
  await user.keyboard("{Escape}");
  expect(go.DeleteKey).not.toHaveBeenCalled();
  await act(async () => made(null));
  expect([off("New version"), off("Delete key")]).toEqual([false, false]);
  // The other way round.
  const answer = held(go.DeleteKey);
  await user.click(button("Delete key"));
  expect(off("New version")).toBe(true);
  await user.click(button("New version"));
  await rightClick(user, await row("signing"));
  expect(entries()).toEqual(["Copy name", "Copy address", "New version", "Open in the Azure portal", "Asking Azure…"]);
  expect(entry("New version").getAttribute("aria-disabled")).toBe("true");
  await user.click(entry("New version"));
  await user.keyboard("{Escape}");
  expect(go.NewKeyVersion).toHaveBeenCalledOnce();
  // Nor is anything else deleted meanwhile, as with two secrets.
  await user.click(await row("pay"));
  await user.click(await details("pay").findByRole("button", { name: "Delete certificate" }));
  await user.click(await row("db-password"));
  await user.click(await details("db-password").findByRole("button", { name: "Delete secret" }));
  expect(go.DeleteCertificate).not.toHaveBeenCalled();
  expect(go.DeleteSecret).not.toHaveBeenCalled();
  await answer(false);
  expect(rows()).toHaveLength(5);
});

// Azure looks after them, and Go refuses before it asks. Their rows only show where their certificate does not.
test("the key and the secret of a certificate are offered no deletion, and say whose they are", async () => {
  contents["payments-prod"] = [item(Kind.Key, "site", { managed: true }), item(Kind.Secret, "site", { managed: true }), item(Kind.Key, "signing"), item(Kind.Secret, "db-password")];
  const user = await open("payments-prod");
  for (const [kind, label] of [
    ["Keys", "Delete key"],
    ["Secrets", "Delete secret"],
  ] as const) {
    await only(user, kind);
    await user.click(await row("site"));
    await waitFor(() => expect(versions()).toHaveLength(2));
    expect(details("site").getByText(`This ${kind === "Keys" ? "key" : "secret"} belongs to the certificate site. Azure looks after it.`)).toBeTruthy();
    expect(details("site").queryByRole("button", { name: label })).toBeNull();
    await rightClick(user, await row("site"));
    expect(entries().at(-1)).toBe("Open in the Azure portal");
    await user.keyboard("{Escape}");
    // What people look after says nothing of the kind.
    const own = kind === "Keys" ? "signing" : "db-password";
    await user.click(await row(own));
    expect(await details(own).findByRole("button", { name: label })).toBeTruthy();
    expect(details(own).queryByText(/belongs to the certificate/)).toBeNull();
  }
});
