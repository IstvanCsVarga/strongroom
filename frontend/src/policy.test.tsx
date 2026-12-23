import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, onTestFinished, test } from "vitest";
import { Kind, Level, Reason, type PolicyChange, type Want } from "./api";
import { cancelled, contents, go, item, trouble } from "./test/go";
import { later, open, start } from "./test/setup";

// What Go says of a change to an access policy. The window has no words of its own for these.
const changed = "Your access policy on payments-prod is changed. The vault can take a few seconds until it goes by that.";
const already = "Your access policy on payments-prod allows all of that already. Nothing was changed.";
// What the window says in its own words.
const refusal = "You don't have access to thisThe vault uses access policies, and they do not allow you this. Ask someone who manages it for the permissions Get and List.";
const hint = "Writing and deleting are of no use here without reading, so reading is ticked along with them and stays ticked.";
const unclear = "Your access policy may have changed. Strongroom does not send the change again by itself.Reading the vault again closes this, and shows what the vault lets you see by now.Read the vault again";

type User = ReturnType<typeof start>;

const rows = () => screen.queryAllByRole("row").slice(1).map((r) => within(r).getAllByRole("gridcell")[0].textContent!.trim());
const panel = () => within(screen.getByRole("tabpanel", { name: "payments-prod" }));
/** status is what the vault says to a screen reader. */
const status = () => screen.getByRole("tabpanel", { name: "payments-prod" }).querySelector("[role=status]")!.textContent;
/** waiting is what the vault says in place of its list while it waits for Azure. */
const waiting = () => panel().getByRole("heading", { name: "Waiting for Azure to let you in" }).nextElementSibling!.textContent;
/** ways are what the refusal of the vault offers. */
const ways = () => within(panel().getByRole("alert")).getAllByRole("button").map((b) => b.textContent);
const offer = () => screen.findByRole("button", { name: "Give yourself an access policy…" });
const box = () => within(screen.getByRole("dialog"));
const closed = () => waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
/** all are the boxes by their names, row by row. */
const all = ["Secrets", "Keys", "Certificates"].flatMap((kind) => ["Read", "Write", "Delete"].map((level) => `${level} ${kind}`));
const tick = (name: string) => box().getByRole<HTMLInputElement>("checkbox", { name });
const ticked = () => all.filter((name) => tick(name).checked);
const send = () => box().getByRole("button", { name: "Change policy…" });
const cancel = () => box().getByRole("button", { name: "Cancel" });
const off = () => send().getAttribute("aria-disabled") === "true";
/** state is what the dialog says beside its buttons. */
const state = () => send().parentElement!.querySelector("[role=status]")!.textContent;
const reading = (...of: Kind[]): Want[] => of.map((kind) => ({ kind, level: Level.Read }));
/** view shows one kind of what is in the vault, or all of them. */
const view = (user: User, kind: "All" | "Secrets" | "Keys" | "Certificates") => user.click(panel().getByRole("button", { name: new RegExp(`^${kind}`) }));

/** keeps has the vault keep these kinds back, each for its reason, and show the others. */
const keeps = (reasons: Partial<Record<Kind, Reason>>) =>
  go.Items.mockImplementation(async (name, kind) => {
    const why = reasons[kind];
    if (why) throw trouble(why);
    return { items: contents[name].filter((i) => i.kind === kind), next: "" };
  });
const shut = { [Kind.Secret]: Reason.NoPolicy, [Kind.Key]: Reason.NoPolicy, [Kind.Certificate]: Reason.NoPolicy };

/** refused opens a vault that Azure lists and that has no access policy for the user. */
async function refused() {
  keeps(shut);
  return open("payments-prod");
}

/** asked opens the dialog for it as well. */
async function asked() {
  const user = await refused();
  await user.click(await offer());
  return user;
}

/** escape is what the key does to a dialog. It tells whether the dialog has let it. */
const escape = () => {
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  if (!fireEvent(dialog, new Event("cancel", { cancelable: true }))) return false;
  dialog.close();
  fireEvent(dialog, new Event("close"));
  return true;
};

/** handsBack gives the test a dialog as browsers have it: it takes the keyboard, and gives it back when it closes to what had it before, if that is still there. */
function handsBack() {
  const { showModal, close } = HTMLDialogElement.prototype;
  const had = new WeakMap<HTMLDialogElement, Element | null>();
  HTMLDialogElement.prototype.showModal = function () {
    had.set(this, document.activeElement);
    showModal.call(this);
    this.querySelector<HTMLElement>("input, select, button")?.focus();
  };
  HTMLDialogElement.prototype.close = function () {
    close.call(this);
    const before = had.get(this);
    if (before?.isConnected) (before as HTMLElement).focus();
  };
  onTestFinished(() => void Object.assign(HTMLDialogElement.prototype, { showModal, close }));
}

/** key presses Enter where the keyboard is: a button is pressed when the key goes down, and again and again while it is held. */
const key = (repeat: boolean) => {
  const on = document.activeElement!;
  if (fireEvent.keyDown(on, { key: "Enter", code: "Enter", repeat })) fireEvent.click(on);
};
const refresh = () => panel().getByRole("button", { name: "Refresh" });

test("a vault that refuses for lack of an access policy offers one, and nothing is asked before the dialog", async () => {
  const user = await refused();
  await offer();
  const alert = panel().getByRole("alert");
  expect(within(alert).getAllByRole("button").map((b) => [b.textContent, b.className])).toEqual([
    ["Give yourself an access policy…", "primary"],
    ["Try again", ""],
  ]);
  expect(alert.textContent).toBe(`${refusal} If you manage it yourself, you can do that here.Give yourself an access policy…Try againDetailsazure says no-policy`);
  await later(1000);
  expect(go.AllowMe).not.toHaveBeenCalled();
  expect(go.EligibleRoles).not.toHaveBeenCalled(); // a role would not open it
  await user.click(await offer());
  expect(screen.getByRole("dialog", { name: "Your access policy on payments-prod" })).toBeTruthy();
  expect(go.AllowMe).not.toHaveBeenCalled();
});

// Go only changes a vault that Azure lists, so the window does not say that it could.
test("a vault that Azure does not list offers no access policy, and does not say that one can be had here", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoPolicy));
  const user = start();
  await user.type(await screen.findByRole("searchbox", { name: "Find a vault" }), "not-listed{Enter}");
  const alert = await screen.findByRole("alert");
  expect(alert.textContent).toBe(`${refusal}Try againDetailsazure says no-policy`);
});

test("the dialog says what a tick means, and that Strongroom only adds and asks first", async () => {
  await asked();
  expect([...screen.getByRole("dialog").querySelectorAll(":scope > p")].map((p) => p.textContent)).toEqual([
    "Reading shows what is there and reads it, writing makes things and new versions of them, and deleting deletes them and brings them back.",
    "Strongroom adds what you tick to what your policy allows already, and never takes anything away. None of the ticks allows purging. Before anything changes, Strongroom asks you once more, and says all that the policy will allow then.",
  ]);
  expect(box().getAllByRole("button").map((b) => [b.textContent, b.className])).toEqual([["Cancel", ""], ["Change policy…", "primary"]]);
});

test("the dialog starts with reading ticked for what the vault refuses in view", async () => {
  const user = await asked();
  expect(ticked()).toEqual(["Read Secrets", "Read Keys", "Read Certificates"]);
  await user.click(cancel());
  await closed();
  // A vault that shows its secrets and keeps the rest back refuses one kind at a time.
  keeps({ [Kind.Key]: Reason.NoPolicy, [Kind.Certificate]: Reason.NoPolicy });
  await user.keyboard("{F5}");
  await user.click(await screen.findByRole("button", { name: "Details" })); // of the first kind that is missing
  await user.click(await offer());
  expect(ticked()).toEqual(["Read Keys"]);
  await user.click(cancel());
  await view(user, "Certificates");
  await user.click(await offer());
  expect(ticked()).toEqual(["Read Certificates"]);
});

test("each box is named by its column and its row, in a group with the title of the dialog, and the keyboard reaches every one", async () => {
  const user = await asked();
  const dialog = screen.getByRole("dialog", { name: "Your access policy on payments-prod" });
  const group = within(dialog).getByRole("group", { name: "Your access policy on payments-prod" });
  expect(within(group).getAllByRole("checkbox")).toEqual(all.map(tick)); // nine of them, row by row
  expect(dialog.querySelectorAll("input")).toHaveLength(9);
  // What names them is what the grid shows.
  expect(["Read", "Write", "Delete", "Secrets", "Keys", "Certificates"].map((heading) => within(group).getByText(heading).tagName)).toEqual(Array(6).fill("SPAN"));
  expect(document.getElementById(group.getAttribute("aria-describedby")!)!.textContent).toBe(hint);
  // The browser gives the keyboard to the first thing in a dialog that can take it. The made-up browser of the tests does not.
  expect(dialog.querySelector("input, button, select, textarea, [tabindex]")).toBe(tick("Read Secrets"));
  tick("Read Secrets").focus();
  for (const name of all.slice(1)) {
    await user.tab();
    expect(document.activeElement, name).toBe(tick(name));
  }
  await user.keyboard(" ");
  expect(ticked()).toEqual(["Read Secrets", "Read Keys", "Read Certificates", "Delete Certificates"]);
  await user.tab();
  expect(document.activeElement).toBe(cancel());
});

// Strongroom lists what a vault has of a kind before it changes anything of it, and Go refuses writing or deleting without reading.
test("writing or deleting ticks reading of that kind with it, and reading stays ticked while they are", async () => {
  const user = await asked();
  await user.click(tick("Read Keys"));
  expect(ticked()).toEqual(["Read Secrets", "Read Certificates"]);
  await user.click(tick("Delete Keys"));
  expect(ticked()).toEqual(["Read Secrets", "Read Keys", "Delete Keys", "Read Certificates"]);
  const locked = () => all.filter((name) => tick(name).getAttribute("aria-disabled") === "true");
  expect(locked()).toEqual(["Read Keys"]);
  expect(document.getElementById(tick("Read Keys").getAttribute("aria-describedby")!)!.textContent).toBe(hint);
  // Neither the mouse nor the keyboard takes it away.
  await user.click(tick("Read Keys"));
  expect(ticked()).toEqual(["Read Secrets", "Read Keys", "Delete Keys", "Read Certificates"]);
  tick("Read Keys").focus();
  await user.keyboard(" ");
  expect(ticked()).toEqual(["Read Secrets", "Read Keys", "Delete Keys", "Read Certificates"]);
  // It stays as long as one of the two is ticked.
  await user.click(tick("Write Keys"));
  await user.click(tick("Delete Keys"));
  expect([ticked(), locked()]).toEqual([["Read Secrets", "Read Keys", "Write Keys", "Read Certificates"], ["Read Keys"]]);
  await user.click(tick("Write Keys"));
  expect([ticked(), locked()]).toEqual([["Read Secrets", "Read Keys", "Read Certificates"], []]);
  expect(tick("Read Keys").getAttribute("aria-describedby")).toBeNull();
  await user.click(tick("Read Keys"));
  expect(ticked()).toEqual(["Read Secrets", "Read Certificates"]);
  // Reading that was ticked before stays as it is.
  await user.click(tick("Write Secrets"));
  expect([ticked(), locked()]).toEqual([["Read Secrets", "Write Secrets", "Read Certificates"], ["Read Secrets"]]);
});

// Go checks all of it, and has the only table that turns a tick into Azure's words.
test("Go gets the name of the vault and the ticks, and nothing else", async () => {
  const user = await asked();
  await user.click(tick("Read Keys"));
  await user.click(tick("Delete Certificates"));
  await user.click(tick("Write Secrets"));
  await user.click(send());
  const sent: [string, Want[]] = ["payments-prod", [
    { kind: Kind.Secret, level: Level.Read },
    { kind: Kind.Secret, level: Level.Write },
    { kind: Kind.Certificate, level: Level.Read },
    { kind: Kind.Certificate, level: Level.Delete },
  ]];
  expect(JSON.stringify(go.AllowMe.mock.calls)).toBe(JSON.stringify([sent]));
  expect(JSON.stringify(sent)).toBe('["payments-prod",[{"kind":"secret","level":"read"},{"kind":"secret","level":"write"},{"kind":"certificate","level":"read"},{"kind":"certificate","level":"delete"}]]');
});

test("with nothing ticked the dialog asks for nothing, and says why", async () => {
  const user = await asked();
  expect([off(), state()]).toEqual([false, ""]);
  for (const name of ticked()) await user.click(tick(name));
  expect([off(), state()]).toEqual([true, "Nothing is ticked."]);
  await user.click(send());
  tick("Read Secrets").focus();
  await user.keyboard("{Enter}");
  expect(go.AllowMe).not.toHaveBeenCalled();
  await user.click(tick("Read Keys"));
  expect([off(), state()]).toEqual([false, ""]);
  await user.keyboard("{Enter}");
  expect(go.AllowMe).toHaveBeenCalledExactlyOnceWith("payments-prod", reading(Kind.Key));
});

test("while Go looks and asks, the dialog stays and nothing is asked twice, and a no leaves it as it was", async () => {
  let answer!: (got: PolicyChange | null) => void;
  go.AllowMe.mockImplementation(() => new Promise((resolve) => (answer = resolve)));
  const user = await asked();
  tick("Read Certificates").focus();
  await user.keyboard("{Enter}");
  expect(state()).toBe("Asking Azure…");
  expect(document.activeElement).toBe(send()); // the boxes let go of the keyboard, so somebody else has to have it
  expect(off()).toBe(true);
  await user.click(send());
  await user.keyboard("{Enter}");
  expect(go.AllowMe).toHaveBeenCalledOnce(); // once is enough
  // Nothing can be changed, and neither Escape nor Cancel takes away what waits for the answer.
  expect(tick("Read Secrets").closest("fieldset")!.disabled).toBe(true);
  await user.click(tick("Write Keys"));
  expect(ticked()).toEqual(["Read Secrets", "Read Keys", "Read Certificates"]);
  expect(escape()).toBe(false);
  const dialog = screen.getByRole<HTMLDialogElement>("dialog");
  dialog.close(); // what some browsers do at the second Escape
  fireEvent(dialog, new Event("close"));
  expect(screen.getByRole<HTMLDialogElement>("dialog", { name: "Your access policy on payments-prod" }).open).toBe(true);
  expect(cancel().getAttribute("aria-disabled")).toBe("true");
  await user.click(cancel());
  expect(screen.getByRole("dialog")).toBeTruthy();
  expect(cancelled).not.toContain("AllowMe"); // nor does the window give up on a change that may be on its way
  // Nor does the dialog go while Azure takes its time.
  const reads = go.Items.mock.calls.length;
  await later(60_000);
  expect(state()).toBe("Asking Azure…");

  await act(async () => answer(null)); // the user has said no
  expect([off(), state()]).toEqual([false, ""]);
  expect(box().queryByRole("alert")).toBeNull();
  expect(tick("Read Secrets").closest("fieldset")!.disabled).toBe(false);
  expect(cancel().getAttribute("aria-disabled")).toBe("false");
  expect(ticked()).toEqual(["Read Secrets", "Read Keys", "Read Certificates"]);
  // Now it closes as any other, and the vault is where it was.
  expect(escape()).toBe(true);
  await closed();
  expect(go.Items.mock.calls.length).toBe(reads);
  expect(ways()).toEqual(["Give yourself an access policy…", "Try again"]);
  expect(status()).toBe("");
});

// A key that is held down presses again and again. After a quick no, the next of them would bring Go's question back.
test("Enter that is held down asks once", async () => {
  go.AllowMe.mockResolvedValue(null);
  await asked();
  // What a browser makes of Enter in a form: it presses the form's button, unless the page has taken the key.
  const enter = (repeat = false) => fireEvent.keyDown(document.activeElement!, { key: "Enter", repeat }) && fireEvent.click(send());
  const answered = () => waitFor(() => expect(off()).toBe(false));
  for (const at of [() => tick("Read Keys"), send]) {
    go.AllowMe.mockClear();
    at().focus();
    enter();
    expect(off()).toBe(true);
    await answered(); // the user has said no
    for (let i = 0; i < 5; i++) enter(true);
    expect(go.AllowMe).toHaveBeenCalledOnce();
    enter(); // let go, and pressed anew
    expect(go.AllowMe).toHaveBeenCalledTimes(2);
    await answered();
  }
});

test("after a yes the dialog goes, the vault says Go's words and waits for Azure, and it opens by itself", async () => {
  const user = await asked();
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  const before = go.Items.mock.calls.length;
  await user.click(send());
  await closed();
  expect(go.AllowMe).toHaveBeenCalledExactlyOnceWith("payments-prod", reading(Kind.Secret, Kind.Key, Kind.Certificate));
  expect(go.Items.mock.calls.length).toBeGreaterThan(before); // it may work at once
  const told = `${changed} Waiting for Azure to let you in`;
  await waitFor(() => expect(status()).toBe(told));
  expect(waiting()).toBe(`${changed} The vault opens here by itself.`);
  for (let i = 0; i < 3; i++) {
    const tries = go.Items.mock.calls.length;
    await later(10_100);
    expect(go.Items.mock.calls.length).toBeGreaterThan(tries);
    expect(status()).toBe(told);
    expect(screen.queryByRole("alert")).toBeNull();
  }
  keeps({});
  await later(10_100);
  expect(rows()).toHaveLength(5);
  expect(status()).toBe("payments-prod is open now");
  const looks = go.Items.mock.calls.length;
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(looks);
  expect(go.AllowMe).toHaveBeenCalledOnce();
});

// A policy for the secrets never opens the keys, however long anybody waits.
test("the vault waits for what the policy lets the user read of what it kept back, and says of nothing else that it is open", async () => {
  keeps({ [Kind.Key]: Reason.NoPolicy, [Kind.Certificate]: Reason.NoPolicy });
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Details" }));
  await user.click(await offer());
  await user.click(tick("Write Secrets")); // which the vault shows already
  await user.click(tick("Write Certificates"));
  await user.click(tick("Read Certificates")); // stays ticked
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  await user.click(send());
  await closed();
  expect(go.AllowMe).toHaveBeenCalledExactlyOnceWith("payments-prod", [
    { kind: Kind.Secret, level: Level.Read },
    { kind: Kind.Secret, level: Level.Write },
    { kind: Kind.Key, level: Level.Read },
    { kind: Kind.Certificate, level: Level.Read },
    { kind: Kind.Certificate, level: Level.Write },
  ]);
  await waitFor(() => expect(waiting()).toBe(`${changed} The keys open here by themselves.`));
  await view(user, "All");
  expect(rows()).toHaveLength(3);
  expect(status()).toBe(`${changed} Keys and certificates are still missing. They come by themselves, as soon as Azure lets you see them.`);
  // The keys open first.
  keeps({ [Kind.Certificate]: Reason.NoPolicy });
  await later(10_100);
  expect(rows()).toHaveLength(4);
  expect(status()).toBe(`${changed} Certificates are still missing. They come by themselves, as soon as Azure lets you see them.`);
  keeps({});
  await later(10_100);
  expect(rows()).toHaveLength(5);
  expect(status()).toBe("Keys and certificates are open now"); // the secrets were open before
});

test("what was not ticked stays refused, with its offer, while the rest waits and opens", async () => {
  const user = await asked();
  await user.click(tick("Read Keys"));
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  await user.click(send());
  await closed();
  await waitFor(() => expect(status()).toBe(`${changed} Secrets and certificates are still missing. They come by themselves, as soon as Azure lets you see them.Keys are missing. You don't have access to this.Details`));
  keeps({ [Kind.Key]: Reason.NoPolicy });
  await later(10_100);
  expect(rows()).toHaveLength(4);
  expect(status()).toBe("Secrets and certificates are open nowKeys are missing. You don't have access to this.Details");
  const looks = go.Items.mock.calls.length;
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(looks); // nobody waits for the keys
  await user.click(panel().getByRole("button", { name: "Details" }));
  expect(ways()).toEqual(["Give yourself an access policy…", "Try again"]);
});

// Go's answer can come long after the press: it looks, and the user reads its question. The vault can have
// answered otherwise by then.
test.each<[string, Partial<Record<Kind, Reason>>]>([
  ["goes on keeping it back", shut],
  ["opens at once", {}],
])("what the vault keeps back when Go answers is waited for, also if it was being read at the press: the vault %s", async (_, then) => {
  const user = await asked();
  go.AllowMe.mockRejectedValueOnce(trouble(Reason.SignIn, { message: "Azure asks for more proof that it is you", signIn: "what-go-made-up" }));
  await user.click(send());
  // The sign-in has the vault read again, and that takes a moment.
  const refusals: (() => void)[] = [];
  go.Items.mockImplementation(() => new Promise((_, refuse) => refusals.push(() => refuse(trouble(Reason.NoPolicy)))));
  await user.click(await box().findByRole("button", { name: "Sign in" }));
  await waitFor(() => expect(refusals).toHaveLength(3));
  let answer!: (got: PolicyChange) => void;
  go.AllowMe.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  await user.click(send());
  expect(state()).toBe("Asking Azure…");
  await act(async () => refusals.splice(0).forEach((refuse) => refuse()));
  keeps(then);
  await act(async () => answer({ changed: true, message: changed }));
  await closed();
  if (then === shut) {
    await waitFor(() => expect(waiting()).toBe(`${changed} The vault opens here by itself.`));
    expect(status()).toBe(`${changed} Waiting for Azure to let you in`);
    keeps({});
    await later(10_100);
  }
  await waitFor(() => expect(rows()).toHaveLength(5));
  expect(status()).toBe("payments-prod is open now"); // the vault kept it back when Go answered
  expect(screen.queryByRole("alert")).toBeNull();
});

/** slowly has the vault answer for its keys only when the test says so, and for the rest at once. What it answers is what reasons say by then. */
const slowly = (reasons: Partial<Record<Kind, Reason>>) => {
  const held: (() => void)[] = [];
  go.Items.mockImplementation(async (name, kind) => {
    if (kind === Kind.Key) await new Promise<void>((answer) => held.push(answer));
    const why = reasons[kind];
    if (why) throw trouble(why);
    return { items: contents[name].filter((i) => i.kind === kind), next: "" };
  });
  return () => act(async () => held.splice(0).forEach((answer) => answer()));
};

// The kinds are read one by one, and Go can answer before the vault has for all of them.
test.each<[string, Reason | undefined, string]>([
  ["keeps back then is waited for as well", Reason.NoPolicy, "Secrets and keys"],
  ["lists then is not said to have opened", undefined, "Secrets"],
])("a kind that is still being read when Go answers, and that the vault %s", async (_, keys, waited) => {
  const reasons: Partial<Record<Kind, Reason>> = { ...shut };
  const answer = slowly(reasons);
  const user = await open("payments-prod");
  await view(user, "Secrets");
  await user.click(await offer());
  expect(ticked()).toEqual(["Read Secrets"]);
  await user.click(tick("Read Keys"));
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  await user.click(send());
  await closed();
  await waitFor(() => expect(waiting()).toBe(`${changed} The secrets open here by themselves.`));
  if (!keys) delete reasons[Kind.Key];
  await answer();
  await view(user, "All");
  expect(status()).toBe(`${changed} ${waited} are still missing. They come by themselves, as soon as Azure lets you see them.Certificates are missing. You don't have access to this.Details`);
  keeps({ [Kind.Certificate]: Reason.NoPolicy });
  await later(10_100);
  expect(rows()).toHaveLength(4);
  expect(status()).toBe(`${waited} are open nowCertificates are missing. You don't have access to this.Details`);
});

// Azure was busy when the vault asked for the keys, so nobody knows yet what it would have said.
test("a kind whose last read Azure did not answer is waited for as well", async () => {
  keeps({ ...shut, [Kind.Key]: Reason.Throttled });
  const user = await open("payments-prod");
  await view(user, "Secrets");
  await user.click(await offer());
  await user.click(tick("Read Keys"));
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  keeps(shut); // Azure answers for the keys by now, and the vault does not go by the policy yet
  await user.click(send());
  await closed();
  await view(user, "All");
  await waitFor(() => expect(status()).toBe(`${changed} Secrets and keys are still missing. They come by themselves, as soon as Azure lets you see them.Certificates are missing. You don't have access to this.Details`));
  keeps({ [Kind.Certificate]: Reason.NoPolicy });
  await later(10_100);
  expect(rows()).toHaveLength(4);
  expect(status()).toBe("Secrets and keys are open nowCertificates are missing. You don't have access to this.Details");
});

// A look without an answer says nothing about the policy: the network was away for a moment, or Azure was busy.
test.each([Reason.Unreachable, Reason.Throttled, Reason.Intercepted])("a look that Azure does not answer does not end the wait for an access policy: %s", async (reason) => {
  const user = await asked();
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  await user.click(send());
  await closed();
  await waitFor(() => expect(waiting()).toBe(`${changed} The vault opens here by itself.`));
  go.Items.mockRejectedValue(trouble(reason));
  await later(10_100);
  expect(waiting()).toBe(`${changed} The vault opens here by itself.`);
  expect(screen.queryByRole("alert")).toBeNull();
  keeps({});
  await later(10_100);
  expect(rows()).toHaveLength(5);
  expect(status()).toBe("payments-prod is open now");
});

test("waiting for an access policy ends after ten minutes, with the refusal and its offer", async () => {
  const user = await asked();
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  await user.click(send());
  await closed();
  // Azure can take that long, so the vault goes on looking until then.
  for (let i = 0; i < 58; i++) await later(10_100);
  const before = go.Items.mock.calls.length;
  await later(10_100); // 9 minutes and 56 seconds
  expect(go.Items.mock.calls.length).toBeGreaterThan(before);
  expect(waiting()).toBe(`${changed} The vault opens here by itself.`);
  expect(screen.queryByRole("alert")).toBeNull();
  for (let i = 0; i < 2; i++) await later(10_100);
  expect(ways()).toEqual(["Give yourself an access policy…", "Try again"]);
  expect(status()).toBe("");
  const looks = go.Items.mock.calls.length;
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(looks);
});

// A policy does not open what a firewall keeps back, and no wait is said of that.
test("after a yes the vault waits for what it keeps back for lack of a permission, and says of what it keeps back for another reason what that reason is", async () => {
  keeps({ [Kind.Secret]: Reason.NoPolicy, [Kind.Key]: Reason.Firewall });
  const user = await open("payments-prod");
  await view(user, "Secrets");
  await user.click(await offer());
  await user.click(tick("Read Keys"));
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  await user.click(send());
  await closed();
  await waitFor(() => expect(waiting()).toBe(`${changed} The secrets open here by themselves.`));
  expect(status()).toBe(`${changed} Waiting for Azure to let you in`);
  const refusal = /^The vault's firewall keeps you outIt does not accept the address you connect from\./;
  const keys = () => {
    expect(panel().queryByRole("heading", { name: "Waiting for Azure to let you in" })).toBeNull();
    expect(panel().getByRole("alert").textContent).toMatch(refusal);
    expect(ways()).toEqual(["Try again"]);
  };
  await view(user, "Keys");
  keys();
  expect(status()).toBe(changed); // Go's words, once
  await view(user, "All");
  expect(status()).toBe(`${changed} Secrets are still missing. They come by themselves, as soon as Azure lets you see them.Keys are missing. The vault's firewall keeps you out.Details`);
  // The secrets open, and the keys stay as they are.
  keeps({ [Kind.Key]: Reason.Firewall });
  await later(10_100);
  expect(rows()).toHaveLength(4); // all but the key
  expect(status()).toBe(`Secrets are open now${changed}Keys are missing. The vault's firewall keeps you out.Details`);
  await view(user, "Keys");
  keys();
  const looks = go.Items.mock.calls.length;
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(looks); // nobody waits for the keys
  keys();
});

// The secrets are open already, so no list tells whether the vault goes by the policy yet.
test("where the policy opens nothing that the vault keeps back, the vault says Go's words and waits for nothing", async () => {
  keeps({ [Kind.Key]: Reason.NoPolicy });
  const user = await open("payments-prod");
  await user.click(await screen.findByRole("button", { name: "Details" }));
  await user.click(await offer());
  await user.click(tick("Read Keys"));
  await user.click(tick("Delete Secrets"));
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  const reads = go.Items.mock.calls.length;
  await user.click(send());
  await closed();
  const line = screen.getByText(changed).closest("p")!;
  expect([line.className, !!line.closest("[role=status]")]).toEqual(["partly done", true]);
  expect(screen.queryByText(/Waiting for Azure|still missing|open now/)).toBeNull();
  expect(ways()).toEqual(["Give yourself an access policy…", "Try again"]); // the keys are as shut as before
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(reads);
  expect(screen.queryByText(/open now/)).toBeNull();
});

// Go has looked at the policy, and the vault can still refuse: it takes a moment to go by a policy that was changed
// just before, as after a change that got no clear answer and that worked all the same.
test("where the policy allows all of it already, the dialog goes as after a change, and the vault says Go's words and opens by itself", async () => {
  const user = await asked();
  go.AllowMe.mockResolvedValueOnce({ changed: false, message: already });
  const before = go.Items.mock.calls.length;
  await user.click(send());
  await closed();
  expect(go.Items.mock.calls.length).toBeGreaterThan(before);
  await waitFor(() => expect(waiting()).toBe(`${already} The vault opens here by itself.`));
  expect(status()).toBe(`${already} Waiting for Azure to let you in`);
  expect(screen.queryByRole("alert")).toBeNull();
  keeps({});
  await later(10_100);
  expect(rows()).toHaveLength(5);
  expect(status()).toBe("payments-prod is open now");
  expect(go.AllowMe).toHaveBeenCalledOnce();
});

test("without a clear answer the dialog says that the policy may have changed, sends nothing again, and offers to read the vault", async () => {
  const user = await asked();
  const reads = go.Items.mock.calls.length;
  go.AllowMe.mockRejectedValueOnce(trouble(Reason.Unsure, { message: "the change was sent, but the answer to it did not end in time" }));
  await user.click(send());
  const alert = await box().findByRole("alert");
  expect(alert.textContent).toBe(`It is not clear whether that worked${unclear}Detailsthe change was sent, but the answer to it did not end in time`);
  expect(within(alert).getAllByRole("button").map((b) => b.textContent)).toEqual(["Read the vault again"]);
  expect(box().getAllByRole("button").filter((b) => b.className === "primary").map((b) => b.textContent)).toEqual(["Read the vault again"]);
  // Nothing is sent again by itself, and the vault stays as it is behind the dialog.
  await later(30_000);
  expect(go.AllowMe).toHaveBeenCalledOnce();
  expect(go.Items.mock.calls.length).toBe(reads);
  expect(ticked()).toEqual(["Read Secrets", "Read Keys", "Read Certificates"]);
  await user.click(within(alert).getByRole("button", { name: "Read the vault again" }));
  await closed();
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads); // only the vault knows
  await later(1000);
  expect(screen.queryByText(/Waiting for Azure to let you in/)).toBeNull(); // and nobody knows that it will open
  expect(ways()).toEqual(["Give yourself an access policy…", "Try again"]);
  expect(go.AllowMe).toHaveBeenCalledOnce();
});

// The policy may have changed whatever the user does next.
test.each<[string, (user: User) => Promise<unknown>]>([
  ["Cancel", (user) => user.click(cancel())],
  ["Escape", async () => expect(escape()).toBe(true)],
  ["Cancel after other ticks", async (user) => {
    await user.click(tick("Write Keys"));
    expect(box().queryByRole("alert")).toBeNull(); // that was about what was ticked then
    await user.click(cancel());
  }],
  ["Cancel after a later no", async (user) => {
    go.AllowMe.mockRejectedValueOnce(trouble(Reason.NotAllowed));
    await user.click(send());
    await waitFor(() => expect(box().getByRole("alert").textContent).toMatch(/^You may not change/));
    await user.click(cancel());
  }],
])("after no clear answer the vault is read again when the dialog closes: %s", async (_, leave) => {
  const user = await asked();
  go.AllowMe.mockRejectedValueOnce(trouble(Reason.Unsure, { intercepted: true }));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toBe(`It is not clear whether that workedSomething on your network answered instead of Azure. ${unclear}Detailsazure says unsure`);
  const reads = go.Items.mock.calls.length;
  await later(1000);
  expect(go.Items.mock.calls.length).toBe(reads);
  await leave(user);
  await closed();
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads);
  expect(screen.queryByText(/Waiting for Azure to let you in/)).toBeNull();
});

// Go's own no comes with its reason. A call that ends otherwise, as when Go has crashed, may have sent the change.
test("a change that ends without an answer of Go's is not clear either", async () => {
  const user = await asked();
  go.AllowMe.mockRejectedValueOnce(new Error("the call did not come back"));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toBe(`It is not clear whether that worked${unclear}Detailsthe call did not come back`);
  const reads = go.Items.mock.calls.length;
  await user.click(cancel());
  await closed();
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads);
});

// No list shows whether the user may delete or write by now, and the vault lists what they wanted to read of it.
const retry = "Your access policy may have changed. Strongroom does not send the change again by itself.Close this and try once more what the vault refused: that shows whether your policy allows it by now.Close";

test("without a clear answer about a policy for a change, the dialog says to try the change once more, and does not have the vault read again", async () => {
  const user = await open("payments-prod", "db-password");
  const refusal = await lacking(user, "db-password", "Delete secret", go.DeleteSecret);
  await user.click(within(refusal).getByRole("button", { name: "Give yourself an access policy…" }));
  const reads = go.Items.mock.calls.length;
  go.AllowMe.mockRejectedValueOnce(trouble(Reason.Unsure, { intercepted: true }));
  await user.click(send());
  const alert = await box().findByRole("alert");
  expect(alert.textContent).toBe(`It is not clear whether that workedSomething on your network answered instead of Azure. ${retry}Detailsazure says unsure`);
  expect(box().queryByText(/Read the vault again|Reading the vault again/)).toBeNull();
  expect(within(alert).getAllByRole("button").map((b) => b.textContent)).toEqual(["Close"]);
  expect(box().getAllByRole("button").filter((b) => b.className === "primary").map((b) => b.textContent)).toEqual(["Close"]);
  await user.click(within(alert).getByRole("button", { name: "Close" }));
  await closed();
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(reads);
  expect(go.AllowMe).toHaveBeenCalledOnce();
  expect(go.DeleteSecret).toHaveBeenCalledOnce();
  // Nothing says that the policy allows it now, so what the vault has refused is as it was.
  expect(details("db-password").getByRole("alert")).toBe(refusal);
  expect(status()).toBe("");
});

test.each<[string, (user: User) => Promise<unknown>]>([
  ["Cancel", (user) => user.click(cancel())],
  ["Escape", async () => expect(escape()).toBe(true)],
  ["Cancel after other ticks", async (user) => {
    await user.click(tick("Write Keys"));
    await user.click(cancel());
  }],
])("after no clear answer about a policy for a change, the vault is not read again when the dialog closes: %s", async (_, leave) => {
  const user = await open("payments-prod", "db-password");
  await user.click(within(await lacking(user, "db-password", "Delete secret", go.DeleteSecret)).getByRole("button", { name: "Give yourself an access policy…" }));
  const reads = go.Items.mock.calls.length;
  go.AllowMe.mockRejectedValueOnce(new Error("the call did not come back"));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toBe(`It is not clear whether that worked${retry}Detailsthe call did not come back`);
  await leave(user);
  await closed();
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(reads);
});

// The vault shows what the policy lets the user read, and nothing else of it.
test("the dialog only offers to read the vault again where the vault keeps back what the ticks let the user read", async () => {
  keeps({ [Kind.Key]: Reason.NoPolicy });
  const user = await open("payments-prod", "db-password");
  await user.click(within(await lacking(user, "db-password", "Delete secret", go.DeleteSecret)).getByRole("button", { name: "Give yourself an access policy…" }));
  go.AllowMe.mockRejectedValue(trouble(Reason.Unsure));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toBe(`It is not clear whether that worked${retry}Detailsazure says unsure`);
  await user.click(tick("Write Keys")); // and reading with it
  expect(box().queryByRole("alert")).toBeNull();
  const reads = go.Items.mock.calls.length;
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toBe(`It is not clear whether that worked${unclear}Detailsazure says unsure`);
  await user.click(box().getByRole("button", { name: "Read the vault again" }));
  await closed();
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads);
  expect(go.AllowMe).toHaveBeenCalledTimes(2);
});

// The policy may let the user read the keys since the earlier change, whatever the later one was for.
test("the vault is read again when the dialog closes after any change without a clear answer that the vault may open for", async () => {
  keeps({ [Kind.Key]: Reason.NoPolicy });
  const user = await open("payments-prod", "db-password");
  await user.click(within(await lacking(user, "db-password", "Delete secret", go.DeleteSecret)).getByRole("button", { name: "Give yourself an access policy…" }));
  go.AllowMe.mockRejectedValue(trouble(Reason.Unsure));
  await user.click(tick("Read Keys"));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toBe(`It is not clear whether that worked${unclear}Detailsazure says unsure`);
  await user.click(tick("Read Keys"));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toBe(`It is not clear whether that worked${retry}Detailsazure says unsure`);
  const reads = go.Items.mock.calls.length;
  await user.click(box().getByRole("button", { name: "Close" }));
  await closed();
  expect(go.Items.mock.calls.length).toBeGreaterThan(reads);
  expect(go.AllowMe).toHaveBeenCalledTimes(2);
});

// Enter on the button sends the form, again and again while it is held.
test("a key that is still down when a change gets no clear answer does not send the change again", async () => {
  await asked();
  const enter = (repeat: boolean) => {
    const on = document.activeElement!;
    if (fireEvent.keyDown(on, { key: "Enter", code: "Enter", repeat })) fireEvent.click(on);
  };
  let fail!: (e: unknown) => void;
  go.AllowMe.mockImplementationOnce(() => new Promise((_, reject) => (fail = reject)));
  act(() => send().focus());
  enter(false);
  enter(true);
  await act(async () => fail(trouble(Reason.Unsure)));
  expect(box().getByRole("alert").textContent).toMatch(/Your access policy may have changed/);
  enter(true);
  enter(true);
  expect(go.AllowMe).toHaveBeenCalledOnce();
  expect(box().getByRole("alert").textContent).toMatch(/Your access policy may have changed/);
  // Tab still leads on, and once the key has come up, it is a new press: that one is the user's.
  expect(fireEvent.keyDown(document.activeElement!, { key: "Tab", code: "Tab", repeat: true })).toBe(true);
  enter(false);
  expect(go.AllowMe).toHaveBeenCalledTimes(2);
});

// A form that the browser sends by itself loads the page anew, and with it everything that the window knows.
test("the dialog never lets the browser send its form, whatever state it is in", async () => {
  const user = await asked();
  const form = send().closest("form")!;
  let answer!: (got: PolicyChange | null) => void;
  go.AllowMe.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  expect(fireEvent.submit(form)).toBe(false);
  expect(state()).toBe("Asking Azure…");
  expect(fireEvent.submit(form)).toBe(false); // while Go is asked
  await act(async () => answer(null)); // the user says no
  expect(state()).toBe("");
  for (const name of ticked()) await user.click(tick(name));
  expect(state()).toBe("Nothing is ticked.");
  expect(fireEvent.submit(form)).toBe(false);
  expect(go.AllowMe).toHaveBeenCalledOnce();
});

// The dialog gives the keyboard back to the button that has opened it, and Enter presses again while it is held.
test("a key that is still down after Cancel does not open the dialog again", async () => {
  handsBack();
  await refused();
  const offered = await offer();
  act(() => offered.focus());
  key(false);
  act(() => cancel().focus());
  key(false);
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(document.activeElement).toBe(offered);
  key(true);
  key(true);
  expect(screen.queryByRole("dialog")).toBeNull();
  key(false); // a new press is the user's
  expect(screen.getByRole("dialog", { name: "Your access policy on payments-prod" })).toBeTruthy();
  expect(go.AllowMe).not.toHaveBeenCalled();
});

// Azure's management answers a change of a policy, not the vault, so nothing is said that only a vault could say.
test.each([
  // Azure's no to the change. Who gets it may be in the vault's access policies already, and lack a permission there.
  [trouble(Reason.NotAllowed, { message: "The client 'ada@contoso.com' does not have authorization to perform action 'Microsoft.KeyVault/vaults/accessPolicies/write'" }), /^You may not change this vault's access policiesThat takes a role such as Key Vault Contributor on the vault\. Someone who manages it can add what you need to its access policies\.DetailsThe client 'ada@contoso\.com' does not have authorization/],
  // What Go finds before it asks anybody.
  [trouble(Reason.NoRole, { message: 'payments-prod uses Azure roles, so an access policy would have no effect on it. "Give yourself access" asks for a role instead' }), /^This vault uses Azure rolesAn access policy would have no effect on it\. Cancel, then refresh the vault: where it keeps you out for lack of a role, "Give yourself access" asks for one\.Detailspayments-prod uses Azure roles/],
  [trouble(Reason.WrongTenant, { message: "payments-prod belongs to another tenant than the one that you are signed in to. Azure knows you by another ID in each tenant, so an access policy from here would be for nobody" }), /^This vault belongs to another tenantChange to that tenant at the bottom left, then open the vault again\.Detailspayments-prod belongs to another tenant/],
  [trouble(Reason.Other, { message: "writing or deleting keys is of no use here without reading them: Strongroom lists what a vault has before it creates, deletes or brings back anything. Tick reading for keys as well" }), /^That did not workWriting or deleting keys is of no use here without reading them: Strongroom lists what a vault has before it creates, deletes or brings back anything\. Tick reading for keys as well$/],
  [trouble(Reason.Other, { message: "your access policy on payments-prod has something in it that Strongroom cannot show you, so it leaves the policy as it is. The Azure portal can change it" }), /^That did not workYour access policy on payments-prod has something in it that Strongroom cannot show you, so it leaves the policy as it is\. The Azure portal can change it$/],
  [trouble(Reason.Other, { message: "your access policy on payments-prod has changed meanwhile, so nothing was sent. Try again to see what it allows now" }), /^That did not workYour access policy on payments-prod has changed meanwhile, so nothing was sent\. Try again to see what it allows now$/],
  [trouble(Reason.Other, { message: "an access policy is being changed already. Wait for what Azure says about it" }), /^That did not workAn access policy is being changed already\. Wait for what Azure says about it$/],
  [trouble(Reason.NotFound), /^Azure does not know this vault any moreSomebody may have deleted or moved it\.Detailsazure says not-found$/],
  [trouble(Reason.Throttled), /^Azure asks you to slow downAzure is getting too many requests\. Wait a few seconds, then try again\.Detailsazure says throttled$/],
  [trouble(Reason.Unreachable), /^No answer from AzureCheck your connection, then try again\.Detailsazure says unreachable$/],
  [trouble(Reason.Intercepted), /^Something on your network answers instead of Azure/],
])("a change that Go or Azure refuses is explained in the dialog, which stays as it was: %#", async (problem, text) => {
  const user = await asked();
  await user.click(tick("Write Keys"));
  const reads = go.Items.mock.calls.length;
  go.AllowMe.mockRejectedValueOnce(problem);
  await user.click(send());
  const alert = await box().findByRole("alert");
  expect(alert.textContent).toMatch(text);
  expect(within(alert).queryAllByRole("button")).toEqual([]);
  expect([off(), state()]).toEqual([false, ""]);
  expect(ticked()).toEqual(["Read Secrets", "Read Keys", "Write Keys", "Read Certificates"]);
  expect(send().className).toBe("primary");
  // The next try starts without it.
  go.AllowMe.mockImplementationOnce(() => new Promise(() => {}));
  await user.click(send());
  expect(box().queryByRole("alert")).toBeNull();
  expect(go.AllowMe).toHaveBeenCalledTimes(2);
  // A no has changed nothing, so the vault is not asked again.
  await later(1000);
  expect(go.Items.mock.calls.length).toBe(reads);
});

test("after a no the dialog closes as any other, and the vault is not read again", async () => {
  const user = await asked();
  const reads = go.Items.mock.calls.length;
  go.AllowMe.mockRejectedValueOnce(trouble(Reason.NotAllowed));
  await user.click(send());
  await box().findByRole("alert");
  await user.click(tick("Write Keys"));
  expect(box().queryByRole("alert")).toBeNull(); // it was about what was ticked then
  await user.click(cancel());
  await closed();
  await later(1000);
  expect(go.Items.mock.calls.length).toBe(reads);
  expect(ways()).toEqual(["Give yourself an access policy…", "Try again"]);
});

// Whoever manages a vault writes what is in its access policies, and Go's words can quote Azure.
test.each([
  ["after a change", true],
  ["where the policy allows it already", false],
])("text from Go about an access policy is never markup: %s", async (_, changed) => {
  const evil = `<img src=x onerror="document.title='owned'"><b>bold</b>`;
  const user = await asked();
  go.AllowMe.mockRejectedValueOnce(trouble(Reason.Other, { message: evil }));
  await user.click(send());
  expect((await box().findByRole("alert")).textContent).toContain(evil);
  expect(document.querySelector("img, b")).toBeNull();
  // Where the vault waits for the policy.
  go.AllowMe.mockResolvedValue({ changed, message: evil });
  await user.click(send());
  await closed();
  await waitFor(() => expect(waiting()).toBe(`${evil} The vault opens here by itself.`));
  expect(status()).toBe(`${evil} Waiting for Azure to let you in`);
  expect(document.querySelector("img, b")).toBeNull();
  // And where it has nothing to wait for.
  keeps({});
  await later(10_100);
  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  await user.click(within(await lacking(user, "db-password", "Delete secret", go.DeleteSecret)).getByRole("button"));
  await user.click(send());
  await closed();
  expect(screen.getByText(evil).closest("[role=status]")).toBeTruthy();
  expect(document.querySelector("img, b")).toBeNull();
  expect(document.title).not.toBe("owned");
});

test("where Azure wants a new sign-in for the change, the dialog offers it, and nothing is sent by itself afterwards", async () => {
  const user = await asked();
  await user.click(tick("Write Keys"));
  go.AllowMe.mockRejectedValueOnce(trouble(Reason.SignIn, { message: "Azure asks for more proof that it is you", signIn: "what-go-made-up" }));
  await user.click(send());
  const alert = await box().findByRole("alert");
  expect(alert.textContent).toBe("Azure wants you to sign inAzure asks for more proof that it is youSign in");
  const button = within(alert).getByRole("button", { name: "Sign in" });
  button.focus();
  await user.keyboard("{Enter}");
  expect(go.SignIn).toHaveBeenCalledExactlyOnceWith("what-go-made-up");
  await waitFor(() => expect(screen.getByRole("dialog").querySelector("[role=alert]")).toBeNull());
  // The dialog is still there with what was ticked, and the keyboard has not gone with the button.
  expect(screen.getAllByRole("dialog")).toHaveLength(1);
  expect(ticked()).toEqual(["Read Secrets", "Read Keys", "Write Keys", "Read Certificates"]);
  await waitFor(() => expect(document.activeElement).toBe(send()));
  await later(30_000);
  expect(go.AllowMe).toHaveBeenCalledOnce();
  await user.click(send());
  expect(go.AllowMe).toHaveBeenCalledTimes(2);
});

// The dialog for a role goes when the vault opens before anything was sent: it only offers what opens the vault.
// This one is for writing and deleting as well, which no list shows, and what is ticked in it is the user's.
test("the dialog stays with what is ticked where the vault opens after a sign-in, and nothing is sent by itself", async () => {
  const user = await asked();
  await user.click(tick("Delete Secrets"));
  go.AllowMe.mockRejectedValueOnce(trouble(Reason.SignIn, { message: "Azure asks for more proof that it is you", signIn: "what-go-made-up" }));
  await user.click(send());
  keeps({}); // whoever has signed in now may read it all
  await user.click(await box().findByRole("button", { name: "Sign in" }));
  await waitFor(() => expect(rows()).toHaveLength(5));
  await later(30_000);
  expect(screen.getAllByRole("dialog", { name: "Your access policy on payments-prod" })).toHaveLength(1);
  expect(ticked()).toEqual(["Read Secrets", "Delete Secrets", "Read Keys", "Read Certificates"]);
  expect(box().queryByRole("alert")).toBeNull();
  expect(go.AllowMe).toHaveBeenCalledOnce();
  // What they ticked is still theirs to ask for, and the vault has nothing to wait for then.
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  await user.click(send());
  await closed();
  expect(go.AllowMe).toHaveBeenCalledTimes(2);
  expect(status()).toBe(changed);
  expect(screen.queryByText(/Waiting for Azure|open now/)).toBeNull();
});

// The dialog can be longer than the window, and its buttons stay over what is below the boxes.
test("what went wrong with a change is brought into view in the dialog", async () => {
  const user = await asked();
  const shown: (string | null)[] = [];
  const none = Element.prototype.scrollIntoView;
  Element.prototype.scrollIntoView = function () {
    if (this.closest("dialog")) shown.push(this.textContent);
  };
  try {
    go.AllowMe.mockRejectedValueOnce(trouble(Reason.Throttled));
    await user.click(send());
    expect(shown.splice(0)).toEqual([(await box().findByRole("alert")).textContent]);
  } finally {
    Element.prototype.scrollIntoView = none;
  }
});

// A change that the policy does not allow. Its refusal is in the details of the thing, which are no dialog.
const details = (name: string) => within(screen.getByRole("region", { name }));
/** lacking is what the details of a thing say about a change that Go has refused for lack of a permission. */
const lacking = async (user: User, name: string, label: string, call: { mockRejectedValueOnce: (e: unknown) => unknown }, reason = Reason.NoPolicy) => {
  call.mockRejectedValueOnce(trouble(reason));
  await user.click(await details(name).findByRole("button", { name: label }));
  await waitFor(() => expect(details(name).getByRole("alert").textContent).toMatch(new RegExp(`azure says ${reason}`, "i")));
  return details(name).getByRole("alert");
};

test.each<[string, string, string, () => { mockRejectedValueOnce: (e: unknown) => unknown }, string, string[]]>([
  ["a secret that is not deleted", "db-password", "Delete secret", () => go.DeleteSecret, "permissions List and Delete", ["Read Secrets", "Delete Secrets"]],
  ["a key that is not deleted", "signing", "Delete key", () => go.DeleteKey, "permissions List and Delete for keys", ["Read Keys", "Delete Keys"]],
  ["a certificate that is not deleted", "pay", "Delete certificate", () => go.DeleteCertificate, "permissions List, Get and Delete for certificates", ["Read Certificates", "Delete Certificates"]],
  ["a key that gets no new version", "signing", "New version", () => go.NewKeyVersion, "permissions Get and Create for keys", ["Read Keys", "Write Keys"]],
  ["an older version that does not become the current one", "db-password", "Make current", () => go.MakeCurrent, "permissions Get and Set", ["Read Secrets", "Write Secrets"]],
])("%s for lack of a permission offers an access policy, with what the change takes ticked", async (_, name, label, call, permissions, wants) => {
  const user = await open("payments-prod", name);
  if (label === "Make current") await user.click(await screen.findByTitle("1".repeat(32))); // an older version
  const alert = await lacking(user, name, label, call());
  expect(alert.textContent).toMatch(new RegExp(`^You may not change (secret|key|certificate)s hereThe vault uses access policies, and they do not allow you this\\. Ask someone who manages it for the ${permissions}\\. If you manage it yourself, you can do that here\\.Give yourself an access policy…Detailsazure says no-policy$`));
  expect(within(alert).getAllByRole("button").map((b) => [b.textContent, b.className])).toEqual([["Give yourself an access policy…", "primary"]]);
  expect(go.AllowMe).not.toHaveBeenCalled();
  await user.click(within(alert).getByRole("button"));
  expect(screen.getByRole("dialog", { name: "Your access policy on payments-prod" })).toBeTruthy();
  expect(ticked()).toEqual(wants);
  expect(tick(wants[0]).getAttribute("aria-disabled")).toBe("true"); // reading stays with what the change takes
  expect(go.AllowMe).not.toHaveBeenCalled();
});

test("after an access policy for a change the vault says Go's words and waits for nothing, and the change is not sent by itself", async () => {
  handsBack();
  const user = await open("payments-prod", "db-password");
  const alert = await lacking(user, "db-password", "Delete secret", go.DeleteSecret);
  act(() => within(alert).getByRole("button", { name: "Give yourself an access policy…" }).focus());
  key(false);
  let answer!: (got: PolicyChange) => void;
  go.AllowMe.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  const reads = go.Items.mock.calls.length;
  act(() => send().focus());
  key(false);
  key(true);
  await act(async () => answer({ changed: true, message: changed }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.AllowMe).toHaveBeenCalledExactlyOnceWith("payments-prod", [
    { kind: Kind.Secret, level: Level.Read },
    { kind: Kind.Secret, level: Level.Delete },
  ]);
  const line = screen.getByText(changed).closest("p")!;
  expect([line.className, !!line.closest("[role=status]")]).toEqual(["partly done", true]);
  // The refusal was about the policy as it was, so it goes with the dialog. The keyboard would come back to its
  // button, and goes to one that stays and that changes nothing.
  expect(screen.queryByRole("alert")).toBeNull();
  expect(document.activeElement).toBe(refresh());
  key(true); // the key is still down
  key(true);
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(reads); // the vault is open, so no list tells whether it goes by the policy yet
  expect(screen.queryByText(/Waiting for Azure|still missing|open now/)).toBeNull();
  expect(go.DeleteSecret).toHaveBeenCalledOnce(); // whether to delete now is for the user to say
  expect(rows()).toHaveLength(5);
  await user.click(details("db-password").getByRole("button", { name: "Delete secret" }));
  await waitFor(() => expect(rows()).toHaveLength(4));
  expect(screen.queryByRole("alert")).toBeNull();
});

// What the vault has refused for lack of a permission says nothing about the policy as it is now.
test.each<[string, string, (user: User) => Promise<HTMLElement>, () => { mock: { calls: unknown[] } }]>([
  ["a deletion", "db-password", (user) => lacking(user, "db-password", "Delete secret", go.DeleteSecret), () => go.DeleteSecret],
  ["a new version of a key", "signing", (user) => lacking(user, "signing", "New version", go.NewKeyVersion), () => go.NewKeyVersion],
  ["an older version that was to be the current one", "db-password", async (user) => {
    await user.click(await screen.findByTitle("1".repeat(32)));
    return lacking(user, "db-password", "Make current", go.MakeCurrent);
  }, () => go.MakeCurrent],
  ["a value", "db-password", (user) => lacking(user, "db-password", "Show value", go.Reveal), () => go.Reveal],
])("the refusal of %s goes with the dialog after a yes, and nothing is asked for again by itself", async (_, name, refuse, call) => {
  const user = await open("payments-prod", name);
  await user.click(within(await refuse(user)).getByRole("button", { name: "Give yourself an access policy…" }));
  go.AllowMe.mockResolvedValueOnce({ changed: false, message: already });
  await user.click(send());
  await closed();
  await waitFor(() => expect(details(name).queryByRole("alert")).toBeNull());
  expect(status()).toBe(already);
  await later(30_000);
  expect(call().mock.calls).toHaveLength(1);
  expect(details(name).queryByRole("alert")).toBeNull();
});

// What a key or a certificate is like and which versions a thing has is no secret, and the details read it by themselves.
test.each<[string, string, () => typeof go.KeyDetails | typeof go.CertificateDetails | typeof go.Versions, () => HTMLElement | null]>([
  ["what a key is like", "signing", () => go.KeyDetails, () => details("signing").queryByRole("heading", { name: "Key" })],
  ["what a certificate is like", "pay", () => go.CertificateDetails, () => details("pay").queryByRole("heading", { name: "Certificate" })],
  ["the versions of a key", "signing", () => go.Versions, () => details("signing").queryByRole("group", { name: "Versions" })],
])("the refusal of %s goes with the dialog after a yes, and the details read it again once", async (_, name, call, read) => {
  (call() as typeof go.Versions).mockRejectedValueOnce(trouble(Reason.NoPolicy));
  const user = await open("payments-prod", name);
  await user.click(within(await details(name).findByRole("alert")).getByRole("button", { name: "Give yourself an access policy…" }));
  expect(read()).toBeNull();
  const lists = go.Items.mock.calls.length;
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  await user.click(send());
  await closed();
  await waitFor(() => expect(details(name).queryByRole("alert")).toBeNull());
  await waitFor(() => expect(read()).toBeTruthy());
  await later(30_000);
  expect(call().mock.calls).toHaveLength(2);
  expect(go.Items.mock.calls.length).toBe(lists); // the vault lists all of it, as before
  expect(details(name).queryByRole("alert")).toBeNull();
  expect(status()).toBe(changed);
});

// What the details had read was not refused, so it says nothing about the policy either way. A vault that does not go
// by its new policy yet could refuse it, and the details would lose what they showed.
test.each<[string, string, string, () => { mockRejectedValueOnce: (e: unknown) => unknown }, () => { mock: { calls: unknown[] } }[]]>([
  ["a secret", "db-password", "Delete secret", () => go.DeleteSecret, () => [go.Versions]],
  ["a key", "signing", "Delete key", () => go.DeleteKey, () => [go.Versions, go.KeyDetails]],
  ["a certificate", "pay", "Delete certificate", () => go.DeleteCertificate, () => [go.Versions, go.CertificateDetails]],
])("what the details of %s had read stays after a yes, and is not read again", async (_, name, label, refused, reads) => {
  const user = await open("payments-prod", name);
  await details(name).findByRole("group", { name: "Versions" });
  await user.click(within(await lacking(user, name, label, refused())).getByRole("button", { name: "Give yourself an access policy…" }));
  const before = reads().map((read) => read.mock.calls.length);
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  await user.click(send());
  await closed();
  expect(details(name).queryByRole("alert")).toBeNull();
  await later(30_000);
  expect(reads().map((read) => read.mock.calls.length)).toEqual(before);
  expect(details(name).getByRole("group", { name: "Versions" })).toBeTruthy();
  expect(details(name).queryByRole("alert")).toBeNull();
});

// A vault that does not go by the policy yet refuses again, and says so as before.
test("what the details read again after a yes and the vault still refuses is refused as before, with its offer", async () => {
  go.KeyDetails.mockRejectedValue(trouble(Reason.NoPolicy));
  const user = await open("payments-prod", "signing");
  await user.click(within(await details("signing").findByRole("alert")).getByRole("button", { name: "Give yourself an access policy…" }));
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  let refuse!: () => void;
  go.KeyDetails.mockImplementationOnce(() => new Promise((_, no) => (refuse = () => no(trouble(Reason.NoPolicy)))) as never);
  await user.click(send());
  await closed();
  await waitFor(() => expect(details("signing").queryByRole("alert")).toBeNull()); // until the vault has answered
  await waitFor(() => expect(go.KeyDetails).toHaveBeenCalledTimes(2));
  await act(async () => refuse());
  expect(within(await details("signing").findByRole("alert")).getAllByRole("button").map((b) => b.textContent)).toEqual(["Give yourself an access policy…", "Try again"]);
  await later(30_000);
  expect(go.KeyDetails).toHaveBeenCalledTimes(2);
});

// Only a refusal for lack of a permission was about the policy.
test("what the details say was refused for another reason stays after a yes", async () => {
  const user = await open("payments-prod", "db-password");
  const alerts = () => details("db-password").queryAllByRole("alert").map((alert) => alert.textContent);
  await user.click(await screen.findByTitle("1".repeat(32))); // an older version
  go.Reveal.mockRejectedValueOnce(trouble(Reason.Firewall));
  await user.click(details("db-password").getByRole("button", { name: "Show value" }));
  go.DeleteSecret.mockRejectedValueOnce(trouble(Reason.NoRole));
  await user.click(details("db-password").getByRole("button", { name: "Delete secret" }));
  go.MakeCurrent.mockRejectedValueOnce(trouble(Reason.NoPolicy));
  await user.click(details("db-password").getByRole("button", { name: "Make current" }));
  await waitFor(() => expect(alerts()).toHaveLength(3));
  await user.click(details("db-password").getByRole("button", { name: "Give yourself an access policy…" }));
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  await user.click(send());
  await closed();
  expect(alerts()).toEqual([expect.stringMatching(/^The vault's firewall keeps you out/), expect.stringMatching(/^You may not change secrets hereThe vault uses Azure roles/)]);
});

// The refusal goes, and with it the button that the dialog would give the keyboard back to. What is nearest then
// can be a button that makes something.
test.each<[string, Partial<Record<Kind, Reason>>, "All" | "Keys"]>([
  ["everything", shut, "All"],
  ["its keys", { [Kind.Key]: Reason.NoPolicy }, "Keys"],
])("after a yes to the offer of a vault that keeps %s back, the keyboard is on the button that reads the vault again", async (_, kept, kind) => {
  handsBack();
  keeps(kept);
  const user = await open("payments-prod");
  if (kind !== "All") await view(user, kind);
  const offered = await offer();
  act(() => offered.focus());
  key(false);
  let answer!: (got: PolicyChange) => void;
  go.AllowMe.mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
  act(() => send().focus());
  key(false);
  key(true);
  await act(async () => answer({ changed: true, message: changed }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByRole("alert")).toBeNull();
  expect(document.activeElement).toBe(refresh());
  expect(go.AllowMe).toHaveBeenCalledOnce();
});

// Go says that the policy allows it, and the vault has refused it all the same: it may not go by the policy yet.
test("where the policy allows already what a change takes, the dialog goes, and the vault says Go's words and waits for nothing", async () => {
  const user = await open("payments-prod", "db-password");
  const alert = await lacking(user, "db-password", "Delete secret", go.DeleteSecret);
  await user.click(within(alert).getByRole("button", { name: "Give yourself an access policy…" }));
  go.AllowMe.mockResolvedValueOnce({ changed: false, message: already });
  const reads = go.Items.mock.calls.length;
  await user.click(send());
  await closed();
  const line = screen.getByText(already).closest("p")!;
  expect([line.className, !!line.closest("[role=status]")]).toEqual(["partly done", true]);
  await later(30_000);
  expect(go.Items.mock.calls.length).toBe(reads);
  expect(screen.queryByText(/Waiting for Azure|still missing|open now/)).toBeNull();
  expect(go.DeleteSecret).toHaveBeenCalledOnce(); // whether to delete now is for the user to say
  expect(go.AllowMe).toHaveBeenCalledOnce();
});

// Go's words are the same for every change of a vault's policy, and each of them is about the change that it came with.
test("Go's words about an access policy are said once, and those of a newer change take the place of the older ones", async () => {
  keeps({ [Kind.Key]: Reason.NoPolicy });
  const user = await open("payments-prod", "db-password");
  go.AllowMe.mockResolvedValue({ changed: true, message: changed });
  // A change that the vault has nothing to wait for.
  await user.click(within(await lacking(user, "db-password", "Delete secret", go.DeleteSecret)).getByRole("button"));
  await user.click(send());
  await closed();
  expect(status()).toBe(`${changed}Keys are missing. You don't have access to this.Details`);
  // And one that it waits for.
  await view(user, "Keys");
  await user.click(await offer());
  await user.click(send());
  await closed();
  await waitFor(() => expect(waiting()).toBe(`${changed} The keys open here by themselves.`));
  expect(status()).toBe(`${changed} Waiting for Azure to let you in`);
  await view(user, "All");
  expect(status()).toBe(`${changed} Keys are still missing. They come by themselves, as soon as Azure lets you see them.`);
  keeps({});
  await later(10_100);
  expect(status()).toBe("Keys are open now"); // and nothing about a moment that is over
});

test("Go's words about an access policy are not said again beside a wait that says them", async () => {
  keeps({ [Kind.Key]: Reason.NoPolicy });
  const user = await open("payments-prod");
  go.AllowMe.mockResolvedValue({ changed: true, message: changed });
  await view(user, "Keys");
  await user.click(await offer());
  await user.click(send());
  await closed();
  await view(user, "All");
  const missing = `${changed} Keys are still missing. They come by themselves, as soon as Azure lets you see them.`;
  await waitFor(() => expect(status()).toBe(missing));
  // The next change is for something that no list shows, while the vault still waits for the first one.
  await user.click(screen.getByRole("row", { name: /^db-password\b/ }));
  await user.click(within(await lacking(user, "db-password", "Delete secret", go.DeleteSecret)).getByRole("button"));
  await user.click(send());
  await closed();
  expect(go.AllowMe).toHaveBeenCalledTimes(2);
  expect(status()).toBe(missing);
  // Where the wait does not say them, the vault does.
  await view(user, "Secrets");
  expect(status()).toBe(changed);
});

// They say that the vault can take a few seconds, which is not true for long.
test.each<[string, (user: User) => Promise<unknown>]>([
  ["the vault is read again", (user) => user.keyboard("{F5}")],
  ["ten minutes are over", () => later(600_000)],
])("Go's words about an access policy that the vault has nothing to wait for go when %s", async (_, pass) => {
  const user = await open("payments-prod", "db-password");
  await user.click(within(await lacking(user, "db-password", "Delete secret", go.DeleteSecret)).getByRole("button"));
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  await user.click(send());
  await closed();
  await later(590_000);
  expect(status()).toBe(changed);
  await pass(user);
  await later(1000);
  expect(status()).toBe("");
  expect(rows()).toHaveLength(5);
});

// A policy with List and without Get: the vault lists a thing, and refuses what is in it.
const unread = "You don't have access to thisThe vault uses access policies, and they do not allow you this. Ask someone who manages it for the permissions Get and List.";

test.each<[string, string, () => { mockRejectedValue: (e: unknown) => unknown }, Kind, string]>([
  ["the value of a secret", "db-password", () => go.Reveal, Kind.Secret, "Read Secrets"],
  ["the versions of a secret", "db-password", () => go.Versions, Kind.Secret, "Read Secrets"],
  ["what a key is like", "signing", () => go.KeyDetails, Kind.Key, "Read Keys"],
  ["the versions of a key", "signing", () => go.Versions, Kind.Key, "Read Keys"],
  ["what a certificate is like", "pay", () => go.CertificateDetails, Kind.Certificate, "Read Certificates"],
  ["the versions of a certificate", "pay", () => go.Versions, Kind.Certificate, "Read Certificates"],
])("%s that the vault does not let the user read for lack of a permission offers an access policy, with reading of that kind ticked", async (_, name, call, kind, want) => {
  call().mockRejectedValue(trouble(Reason.NoPolicy));
  const user = await open("payments-prod", name);
  const value = call() === go.Reveal; // which is only read when the user asks for it
  if (value) await user.click(await details(name).findByRole("button", { name: "Show value" }));
  const alert = await details(name).findByRole("alert");
  expect(alert.textContent).toBe(`${unread} If you manage it yourself, you can do that here.Give yourself an access policy…${value ? "" : "Try again"}Detailsazure says no-policy`);
  expect(within(alert).getAllByRole("button").map((b) => [b.textContent, b.className])).toEqual([["Give yourself an access policy…", "primary"], ...(value ? [] : [["Try again", ""]])]);
  expect(details(name).getAllByRole("alert")).toHaveLength(1);
  expect(go.AllowMe).not.toHaveBeenCalled();
  await user.click(within(alert).getByRole("button", { name: "Give yourself an access policy…" }));
  expect(screen.getByRole("dialog", { name: "Your access policy on payments-prod" })).toBeTruthy();
  expect(ticked()).toEqual([want]);
  expect(tick(want).getAttribute("aria-disabled")).toBeNull(); // nothing holds it
  await user.click(send());
  expect(go.AllowMe).toHaveBeenCalledExactlyOnceWith("payments-prod", reading(kind));
});

test("after an access policy for a value, no value is read or copied by itself", async () => {
  handsBack();
  go.Reveal.mockRejectedValueOnce(trouble(Reason.NoPolicy));
  const user = await open("payments-prod", "db-password");
  await user.click(await details("db-password").findByRole("button", { name: "Show value" }));
  await user.click(within(await details("db-password").findByRole("alert")).getByRole("button", { name: "Give yourself an access policy…" }));
  go.AllowMe.mockResolvedValueOnce({ changed: true, message: changed });
  await user.click(send());
  await closed();
  expect(status()).toBe(changed);
  // The keyboard is not on the buttons of the value, which are next to where the offer was.
  expect(document.activeElement).toBe(refresh());
  await later(30_000);
  expect(go.Reveal).toHaveBeenCalledOnce();
  expect(go.Copy).not.toHaveBeenCalled();
  expect(details("db-password").getByRole("img", { name: "Hidden value" })).toBeTruthy();
  // The user asks again.
  await user.click(details("db-password").getByRole("button", { name: "Show value" }));
  expect(await details("db-password").findByText("value of db-password")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

test("what the vault does not let the user read for another reason offers no access policy", async () => {
  for (const reason of [Reason.NoRole, Reason.Firewall, Reason.Throttled, Reason.Other]) {
    for (const call of [go.Reveal, go.Versions, go.KeyDetails, go.CertificateDetails]) call.mockRejectedValue(trouble(reason));
    const user = await open("payments-prod", "db-password");
    await user.click(await details("db-password").findByRole("button", { name: "Show value" }));
    await waitFor(() => expect(details("db-password").getAllByRole("alert")).toHaveLength(2));
    await user.click(screen.getByRole("row", { name: /^signing\b/ }));
    await waitFor(() => expect(details("signing").getAllByRole("alert")).toHaveLength(2));
    await user.click(screen.getByRole("row", { name: /^pay\b/ }));
    await waitFor(() => expect(details("pay").getAllByRole("alert")).toHaveLength(2));
    expect(screen.queryByRole("button", { name: "Give yourself an access policy…" }), reason).toBeNull();
    expect(screen.getByRole("tabpanel").textContent, reason).not.toMatch(/you can do that here/);
    cleanup();
  }
});

// Go only changes a vault that Azure lists.
test("a vault that Azure does not list offers no access policy for what it does not let the user read either", async () => {
  contents["not-listed"] = [item(Kind.Secret, "db-password")];
  for (const call of [go.Reveal, go.Versions]) call.mockRejectedValue(trouble(Reason.NoPolicy));
  const user = start();
  await user.type(await screen.findByRole("searchbox", { name: "Find a vault" }), "not-listed{Enter}");
  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  await user.click(await details("db-password").findByRole("button", { name: "Show value" }));
  await waitFor(() => expect(details("db-password").getAllByRole("alert")).toHaveLength(2));
  expect(details("db-password").getAllByRole("alert").map((alert) => alert.textContent)).toEqual([`${unread}Detailsazure says no-policy`, `${unread}Try againDetailsazure says no-policy`]);
});

// What is refused there is said in the bar with the clipboard, which belongs to no vault.
test("a copy that the vault refuses for lack of a permission offers no access policy in the bar", async () => {
  go.Copy.mockRejectedValue(trouble(Reason.NoPolicy));
  const user = await open("payments-prod", "db-password");
  await user.click(await details("db-password").findByRole("button", { name: "Copy value" }));
  const alert = await within(screen.getByRole("complementary", { name: "Clipboard" })).findByRole("alert");
  expect(alert.textContent).toBe(`${unread}Detailsazure says no-policy`);
  expect(within(alert).queryAllByRole("button")).toEqual([]);
  expect(screen.queryByRole("button", { name: "Give yourself an access policy…" })).toBeNull();
});

test("a change that is refused for another reason offers no access policy", async () => {
  const user = await open("payments-prod", "db-password");
  for (const reason of [Reason.NoRole, Reason.NotAllowed, Reason.Unsure, Reason.Other]) {
    const alert = await lacking(user, "db-password", "Delete secret", go.DeleteSecret, reason);
    expect(within(alert).queryAllByRole("button"), reason).toEqual([]);
    expect(alert.textContent, reason).not.toMatch(/you can do that here/);
  }
});

// Go only changes a vault that Azure lists.
test("a vault that Azure does not list offers no access policy for a change either", async () => {
  contents["not-listed"] = [item(Kind.Secret, "db-password")];
  const user = start();
  await user.type(await screen.findByRole("searchbox", { name: "Find a vault" }), "not-listed{Enter}");
  await user.click(await screen.findByRole("row", { name: /^db-password\b/ }));
  const alert = await lacking(user, "db-password", "Delete secret", go.DeleteSecret);
  expect(alert.textContent).toBe("You may not change secrets hereThe vault uses access policies, and they do not allow you this. Ask someone who manages it for the permissions List and Delete.Detailsazure says no-policy");
});
