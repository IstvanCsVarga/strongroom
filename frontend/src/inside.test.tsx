import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { expect, test } from "vitest";
import { Expiry, Kind, Reason, type Found, type Problem } from "./api";
import { date, moment } from "./format";
import { cancelled, contents, days, go, item, looked, trouble } from "./test/go";
import { later, start } from "./test/setup";

const before = { asked: 3, vaults: 3, at: "2026-06-01T11:30:00Z" };

type Box = ReturnType<typeof within>;

/** ask types into the search for vaults, if there is something to type, and takes the offer to look inside them. */
async function ask(query: string) {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  if (query) await user.type(screen.getByRole("searchbox", { name: "Find a vault" }), query);
  await user.click(screen.getByRole("button", { name: query ? `Look inside all vaults for ${query}` : "Look inside all vaults" }));
  return { user, box: within(await screen.findByRole("dialog", { name: "Look inside all vaults" })) };
}

const found = (box: Box) => within(box.getByRole("list", { name: "Found" })).getAllByRole("button").map((b) => b.textContent);
const tokens = ["api-token secret in payments-prod Expires in 9 days", "old-token Disabled secret in payments-prod"];
const status = (box: Box) => box.getByRole("status").textContent;
const thing = (name: string, vault: string, expires: string | null, more: Partial<Found> = {}): Found => ({ vault, kind: Kind.Secret, name, expires, enabled: true, ...more });
const refused = (vault: string, reason: Reason, kinds = [Kind.Secret, Kind.Key, Kind.Certificate]) =>
  kinds.map((kind) => ({ vault, kind, problem: trouble(reason, { message: "<b>what Azure said</b>" }).cause as Problem }));
/** nothing is the sentence that says that nothing was found, whichever it is. */
const nothing = (box: Box) => box.queryByText(/^(In the vaults that answered, n|N)(o name|othing) /)?.textContent;
/** slow is a look that has asked one vault and waits for the others. */
const slow = () => {
  Object.assign(looked, { running: true, asked: 1, vaults: 3, at: null });
  return new Promise<number>(() => {});
};

// Every vault writes down who has listed what it holds, and some companies
// watch that. So nothing is asked before the user has read it and said so.
test("typing never starts a look, and the first one says what it does", async () => {
  const { user, box } = await ask("token");
  expect(box.getByText(/every vault that Azure lists for you/).textContent).toMatch(
    /3 vaults.*dates and tags.*never a value.*log of every vault.*keeps the names, when each expires and whether it is enabled, until you sign out or quit, and in no file/,
  );
  await later(200);
  expect(go.LookInside).not.toHaveBeenCalled();
  expect(go.FindInside).not.toHaveBeenCalled(); // there is nothing to find yet
  expect(nothing(box)).toBeUndefined();
  await user.click(box.getByRole("button", { name: "Look inside 3 vaults" }));
  await waitFor(() => expect(found(box)).toEqual(tokens));
  expect(go.LookInside).toHaveBeenCalledExactlyOnceWith(3);
  expect(go.FindInside).toHaveBeenLastCalledWith("token", { regex: false, caseSensitive: false }, "");
  expect(status(box)).toBe(`3 of 3 vaults answered in full, ${moment(looked.at)}.`);
  expect(box.queryByText(/log of every vault/)).toBeNull();
  expect(go.Reveal).not.toHaveBeenCalled();
});

// The list at the left can be hours old.
test("if Azure lists another number of vaults than the user was told, none is asked yet", async () => {
  go.LookInside.mockImplementation(async (told) => {
    if (told === 5) Object.assign(looked, { ...before, asked: 5, vaults: 5 });
    return 5;
  });
  const { user, box } = await ask("token");
  await user.click(box.getByRole("button", { name: "Look inside 3 vaults" }));
  await waitFor(() => expect(status(box)).toBe("Azure lists 5 vaults now, not 3, so none was asked."));
  expect(go.LookInside).toHaveBeenCalledExactlyOnceWith(3);
  // The dialog asks Go once more how far the look is, and says what it is about to ask when Go has answered that.
  expect((await box.findByText(/every vault that Azure lists for you/)).textContent).toContain("(5 vaults)");
  expect(box.queryByRole("list", { name: "Found" })).toBeNull();
  await user.click(box.getByRole("button", { name: "Look inside 5 vaults" }));
  await waitFor(() => expect(status(box)).toBe(`5 of 5 vaults answered in full, ${moment(before.at)}.`));
  expect(go.LookInside).toHaveBeenLastCalledWith(5);

  // The same goes for every look after the first.
  go.LookInside.mockResolvedValue(6);
  await user.click(box.getByRole("button", { name: "Look again" }));
  await waitFor(() => expect(status(box)).toBe("Azure lists 6 vaults now, not 5, so none was asked."));
  expect(go.LookInside).toHaveBeenLastCalledWith(5);
  await waitFor(() => expect(found(box)).toEqual(tokens)); // of the last look
  await user.click(box.getByRole("button", { name: "Look inside 6 vaults" }));
  expect(go.LookInside).toHaveBeenLastCalledWith(6);
});

test("what it has found opens in its vault", async () => {
  contents["web-prod"].push(item(Kind.Key, "api-token"));
  const { user, box } = await ask("api");
  await user.click(box.getByRole("button", { name: "Look inside 3 vaults" }));
  await user.click(await box.findByRole("button", { name: "api-token key in web-prod" }));
  expect(await screen.findByRole("region", { name: "api-token" })).toBeTruthy();
  expect(screen.getByRole("tab", { selected: true }).textContent).toBe("web-prod");
  expect(screen.queryByRole("dialog")).toBeNull();
  const vaults = screen.getByRole<HTMLInputElement>("searchbox", { name: "Find a vault" });
  expect(vaults.value).toBe("");
  expect(document.activeElement).not.toBe(vaults); // the user goes on in the vault
  expect(go.AllowVault).not.toHaveBeenCalled(); // Azure has listed it
});

test("the next search is answered from what the last look has found", async () => {
  Object.assign(looked, before);
  const { user, box } = await ask("token");
  await waitFor(() => expect(found(box)).toEqual(tokens));
  expect(status(box)).toBe(`3 of 3 vaults answered in full, ${moment(before.at)}.`);
  expect(box.queryByText(/log of every vault/)).toBeNull();

  const search = box.getByRole("searchbox", { name: "Find in all vaults" }) as HTMLInputElement;
  expect(search.value).toBe("token");
  expect(["autocomplete", "autocorrect", "autocapitalize", "spellcheck"].map((a) => search.getAttribute(a))).toEqual(["off", "off", "off", "false"]);
  await user.clear(search);
  await user.type(search, "COOKIE");
  await waitFor(() => expect(found(box)).toEqual(["cookie-key secret in web-prod"]));
  await user.click(box.getByRole("button", { name: "Match case" }));
  await waitFor(() => expect(go.FindInside).toHaveBeenLastCalledWith("COOKIE", { regex: false, caseSensitive: true }, ""));
  await user.click(box.getByRole("button", { name: "Regular expression" }));
  await waitFor(() => expect(go.FindInside).toHaveBeenLastCalledWith("COOKIE", { regex: true, caseSensitive: true }, ""));
  await user.clear(search);
  await user.type(search, "zebra");
  expect(await box.findByText("No name matches.")).toBeTruthy();
  expect(go.LookInside).not.toHaveBeenCalled();

  // Nobody asks how far a look is that has ended.
  const asked = go.Looked.mock.calls.length;
  for (let i = 0; i < 4; i++) await later(600);
  expect(go.Looked.mock.calls.length).toBe(asked);
});

test("another look replaces what the last one has found", async () => {
  Object.assign(looked, before);
  const { user, box } = await ask("token");
  await waitFor(() => expect(found(box)).toEqual(tokens));
  contents["payments-prod"] = [item(Kind.Secret, "new-token")];
  await user.click(box.getByRole("button", { name: "Look again" }));
  await waitFor(() => expect(found(box)).toEqual(["new-token secret in payments-prod"]));
  expect(go.LookInside).toHaveBeenCalledExactlyOnceWith(3);
  expect(status(box)).toBe(`3 of 3 vaults answered in full, ${moment(looked.at)}.`);
  expect(looked.at).not.toBe(before.at);
});

test("a look says how far it is, shows what it has so far, and can be stopped", async () => {
  contents["web-prod"].push(item(Kind.Secret, "web-token"));
  go.LookInside.mockImplementation(slow);
  const { user, box } = await ask("token");
  await user.click(box.getByRole("button", { name: "Look inside 3 vaults" }));
  expect(await box.findByText("Asked 1 of 3 vaults.")).toBeTruthy();
  await waitFor(() => expect(found(box)).toEqual(tokens));
  expect(box.queryByRole("button", { name: /^Look / })).toBeNull();
  // Whoever uses the keyboard gets to Stop before the first of what was found.
  const [stop, first] = [box.getByRole("button", { name: "Stop" }), within(box.getByRole("list", { name: "Found" })).getAllByRole("button")[0]];
  expect(stop.compareDocumentPosition(first) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

  looked.asked = 2;
  await later(500);
  await waitFor(() => expect(found(box)).toEqual([...tokens, "web-token secret in web-prod"]));
  expect(box.getByText("Asked 2 of 3 vaults.")).toBeTruthy();
  // A screen reader hears the start and the end, not every step.
  expect(status(box)).toBe("Looking inside the vaults…");
  expect(go.LookInside).toHaveBeenCalledOnce();

  await user.click(box.getByRole("button", { name: "Stop" }));
  expect(cancelled).toContain("LookInside");
  Object.assign(looked, { running: false, at: "2026-06-01T12:00:05Z" });
  await later(500);
  await waitFor(() => expect(status(box)).toBe(`Stopped after 2 of 3 vaults: 2 answered in full, ${moment(looked.at)}.`));
  expect(box.getByRole("button", { name: "Look again" })).toBeTruthy();
  expect(found(box)).toHaveLength(3);
  expect(box.queryByRole("alert")).toBeNull(); // the user wanted that
});

test("nothing is said to be missing while vaults are still asked", async () => {
  let end = (_: number) => {};
  go.LookInside.mockImplementation(() => {
    void slow();
    return new Promise((done) => (end = done));
  });
  const { user, box } = await ask("zebra");
  await user.click(box.getByRole("button", { name: "Look inside 3 vaults" }));
  await box.findByText("Asked 1 of 3 vaults.");
  await waitFor(() => expect(go.FindInside).toHaveBeenCalled());
  await later(200);
  expect(nothing(box)).toBeUndefined();
  Object.assign(looked, { running: false, asked: 3, at: before.at });
  end(3);
  expect(await box.findByText("No name matches.")).toBeTruthy();
});

// The button that has opened the dialog is gone by then.
test("closing the dialog ends a look, and the keyboard is back in the search for vaults", async () => {
  go.LookInside.mockImplementation(slow);
  const { user, box } = await ask("token");
  await user.click(box.getByRole("button", { name: "Look inside 3 vaults" }));
  expect(cancelled).not.toContain("LookInside");
  await user.click(box.getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(cancelled).toContain("LookInside");
  const vaults = screen.getByRole("searchbox", { name: "Find a vault" });
  await waitFor(() => expect(document.activeElement).toBe(vaults));

  await user.type(vaults, "token");
  await user.click(screen.getByRole("button", { name: "Look inside all vaults for token" }));
  const dialog = await screen.findByRole<HTMLDialogElement>("dialog");
  expect(document.activeElement).not.toBe(vaults);
  dialog.close();
  fireEvent(dialog, new Event("close")); // what Escape does
  expect(screen.queryByRole("dialog")).toBeNull();
  await waitFor(() => expect(document.activeElement).toBe(vaults));
});

test("vaults that did not show everything are named, each with the reason", async () => {
  go.LookInside.mockImplementation(async () => {
    Object.assign(looked, before, {
      refused: [
        ...refused("finance-prod", Reason.Firewall),
        ...refused("people-prod", Reason.NoRole),
        ...refused("reports-2019", Reason.Unreachable),
        ...refused("web-stg", Reason.NoRole, [Kind.Key, Kind.Certificate]),
      ],
      asked: 7,
      vaults: 7,
    });
    return 3;
  });
  const { user, box } = await ask("token");
  await user.click(box.getByRole("button", { name: "Look inside 3 vaults" }));
  const refusals = (await box.findByText("4 vaults did not show everything that they hold:")).parentElement!;
  expect([...refusals.querySelectorAll("p")].slice(1).map((p) => p.textContent)).toEqual([
    "The vault's firewall keeps you out: finance-prod.",
    "You don't have access to this: people-prod, web-stg (keys and certificates).",
    "No answer from Azure: reports-2019.",
  ]);
  expect(status(box)).toBe(`3 of 7 vaults answered in full, ${moment(before.at)}.`);
  await waitFor(() => expect(found(box)).toEqual(tokens)); // the others have answered
  expect(screen.getByRole("dialog").innerHTML).not.toContain("what Azure said");
});

test("a look that cannot start says why, and what the last one has found stays", async () => {
  Object.assign(looked, before);
  go.LookInside.mockRejectedValue(trouble(Reason.Unreachable));
  const { user, box } = await ask("token");
  await user.click(await box.findByRole("button", { name: "Look again" }));
  expect((await box.findByRole("alert")).textContent).toContain("No answer from Azure");
  await waitFor(() => expect(found(box)).toEqual(tokens));
  expect(status(box)).toBe(`3 of 3 vaults answered in full, ${moment(before.at)}.`);

  // The next try starts without the trouble of the last.
  go.LookInside.mockImplementation(() => new Promise(() => {}));
  await user.click(box.getByRole("button", { name: "Look again" }));
  expect(box.queryByRole("alert")).toBeNull();
  expect(status(box)).toBe("Looking inside the vaults…");
});

test("more than fits is counted, and a pattern that means nothing is explained", async () => {
  Object.assign(looked, before);
  go.FindInside.mockResolvedValue({ items: [{ vault: "sandbox", kind: Kind.Secret, name: "token-0001", expires: null, enabled: true }], total: 1240 });
  const { user, box } = await ask("token");
  expect(await box.findByText("These are the first 1 of 1,240. Type more of the name to see fewer.")).toBeTruthy();
  go.FindInside.mockRejectedValue(trouble(Reason.Other, { message: "missing closing )" }));
  await user.click(box.getByRole("button", { name: "Regular expression" }));
  await user.type(box.getByRole("searchbox", { name: "Find in all vaults" }), "(");
  expect(await box.findByText("Missing closing )")).toBeTruthy();
});

// "The audit says that some secrets never expire." Go knows the dates, so it
// decides what a choice shows and in which order, and the window words them
// as a vault's list does.
test("a choice next to the search lists what has expired, what expires soon, or what has no expiry date", async () => {
  Object.assign(looked, before);
  const far = days(71);
  const answers = {
    [Expiry.$zero]: [thing("api-token", "payments-prod", days(9)), thing("bank-token", "payments-prod", far), thing("old-token", "payments-prod", null, { enabled: false })],
    // The nearest to today first, which is not the order of the names.
    [Expiry.Expired]: [thing("www", "web-prod", days(-35), { kind: Kind.Certificate }), thing("retired-token", "web-prod", days(-400), { enabled: false })],
    [Expiry.ExpiresSoon]: [thing("web-token", "web-prod", days(2)), thing("api-token", "payments-prod", days(9))],
    [Expiry.NoExpiry]: [thing("signing", "payments-prod", null, { kind: Kind.Key }), thing("old-token", "payments-prod", null, { enabled: false })],
  };
  go.FindInside.mockImplementation(async (query, _options, expiry) => {
    const items = answers[expiry].filter((i) => i.name.includes(query));
    return { items, total: items.length };
  });
  const { user, box } = await ask("token");
  const choice = within(box.getByRole("group", { name: "Expiry" }));
  const pressed = () => choice.getAllByRole("button").map((b) => `${b.textContent} ${b.getAttribute("aria-pressed")}`);
  const dates = () => [...box.getByRole("list", { name: "Found" }).querySelectorAll("[data-level]")].map((d) => `${d.textContent} ${d.getAttribute("data-level")}`);
  await waitFor(() => expect(found(box)).toEqual([tokens[0], `bank-token secret in payments-prod ${date(far)}`, tokens[1]]));
  expect(pressed()).toEqual(["All true", "Expired false", "Expires soon false", "No expiry false"]);
  expect(dates()).toEqual(["Expires in 9 days warn", `${date(far)} `]);

  // Together with what is typed.
  await user.click(choice.getByRole("button", { name: "Expired" }));
  await waitFor(() => expect(found(box)).toEqual(["retired-token Disabled secret in web-prod Expired 13 months ago"]));
  expect(go.FindInside).toHaveBeenLastCalledWith("token", { regex: false, caseSensitive: false }, "expired");
  expect(pressed()).toEqual(["All false", "Expired true", "Expires soon false", "No expiry false"]);
  // Without a name it is all of them.
  await user.clear(box.getByRole("searchbox", { name: "Find in all vaults" }));
  await waitFor(() => expect(found(box)).toEqual(["www certificate in web-prod Expired 35 days ago", "retired-token Disabled secret in web-prod Expired 13 months ago"]));
  expect(go.FindInside).toHaveBeenLastCalledWith("", { regex: false, caseSensitive: false }, "expired");
  expect(dates()).toEqual(["Expired 35 days ago bad", "Expired 13 months ago bad"]);

  await user.click(choice.getByRole("button", { name: "Expires soon" }));
  await waitFor(() => expect(found(box)).toEqual(["web-token secret in web-prod Expires in 2 days", tokens[0]]));
  expect(go.FindInside).toHaveBeenLastCalledWith("", { regex: false, caseSensitive: false }, "soon");
  expect(pressed()).toEqual(["All false", "Expired false", "Expires soon true", "No expiry false"]);
  expect(dates()).toEqual(["Expires in 2 days warn", "Expires in 9 days warn"]);

  await user.click(choice.getByRole("button", { name: "No expiry" }));
  await waitFor(() => expect(found(box)).toEqual(["signing key in payments-prod", tokens[1]]));
  expect(go.FindInside).toHaveBeenLastCalledWith("", { regex: false, caseSensitive: false }, "none");
  expect(pressed()).toEqual(["All false", "Expired false", "Expires soon false", "No expiry true"]);
  expect(dates()).toEqual([]);
  await user.click(box.getByRole("button", { name: "Match case" }));
  await waitFor(() => expect(go.FindInside).toHaveBeenLastCalledWith("", { regex: false, caseSensitive: true }, "none"));

  await user.click(choice.getByRole("button", { name: "All" }));
  await waitFor(() => expect(found(box)).toHaveLength(3));
  expect(go.FindInside).toHaveBeenLastCalledWith("", { regex: false, caseSensitive: true }, "");
  expect(go.LookInside).not.toHaveBeenCalled(); // a choice asks no vault
});

test("if nothing is left, the dialog says so in the words of the choice", async () => {
  Object.assign(looked, before);
  const { user, box } = await ask("zebra");
  const choose = async (choice: string) => {
    await user.click(box.getByRole("button", { name: choice }));
    await waitFor(() => expect(nothing(box)).toBeTruthy());
    return nothing(box);
  };
  await waitFor(() => expect(nothing(box)).toBe("No name matches."));
  expect(await choose("Expired")).toBe("No name that matches has expired.");
  expect(await choose("Expires soon")).toBe("No name that matches expires soon.");
  expect(await choose("No expiry")).toBe("No name that matches is without an expiry date.");

  go.FindInside.mockResolvedValue({ items: [], total: 0 });
  await user.clear(box.getByRole("searchbox", { name: "Find in all vaults" }));
  await waitFor(() => expect(nothing(box)).toBe("Nothing is without an expiry date."));
  expect(await choose("Expires soon")).toBe("Nothing expires soon.");
  expect(await choose("Expired")).toBe("Nothing has expired.");
  expect(await choose("All")).toBe("Nothing was found.");
});

// An audit reads "nothing" as a clean result. It is one only of the vaults that
// were asked and have shown what they hold, and the lines beside it say which
// were not.
for (const [why, look, beside] of [
  ["was stopped", { asked: 1 }, /^Stopped after 1 of 3 vaults: 1 answered in full/],
  ["a vault has refused in part", { refused: refused("web-prod", Reason.Firewall, [Kind.Key]) }, "1 vault did not show everything that it holds:"],
] as const) {
  test(`after a look that ${why}, nothing is said to be missing but in the vaults that answered`, async () => {
    Object.assign(looked, before, look);
    go.FindInside.mockResolvedValue({ items: [], total: 0 });
    const { user, box } = await ask("zebra");
    const choose = async (choice: string) => {
      await user.click(box.getByRole("button", { name: choice }));
      await waitFor(() => expect(nothing(box)).toBeTruthy());
      return nothing(box);
    };
    await waitFor(() => expect(nothing(box)).toBe("In the vaults that answered, no name matches."));
    expect(await choose("Expired")).toBe("In the vaults that answered, no name that matches has expired.");
    await user.clear(box.getByRole("searchbox", { name: "Find in all vaults" }));
    await waitFor(() => expect(nothing(box)).toBe("In the vaults that answered, nothing has expired."));
    expect(await choose("Expires soon")).toBe("In the vaults that answered, nothing expires soon.");
    expect(await choose("No expiry")).toBe("In the vaults that answered, nothing is without an expiry date.");
    expect(await choose("All")).toBe("In the vaults that answered, nothing was found.");
    expect(box.getByText(beside)).toBeTruthy();
  });
}

// Go answers from what it keeps, but not in no time.
test("what Go has answered before is never shown as the answer to another choice", async () => {
  Object.assign(looked, before);
  const answers = {
    [Expiry.$zero]: [thing("old-token", "payments-prod", null, { enabled: false })],
    [Expiry.Expired]: [],
    [Expiry.ExpiresSoon]: [thing("api-token", "payments-prod", days(9))],
    [Expiry.NoExpiry]: [],
  };
  let slow = false;
  let answer = () => {};
  go.FindInside.mockImplementation(async (query, _options, expiry) => {
    if (slow) await new Promise<void>((done) => (answer = done));
    const items = answers[expiry].filter((i) => i.name.includes(query));
    return { items, total: items.length };
  });
  const { user, box } = await ask("");
  const choose = async (choice: string) => {
    await user.click(box.getByRole("button", { name: choice }));
    await later(200);
    expect(go.FindInside).toHaveBeenLastCalledWith(expect.anything(), expect.anything(), { Expired: "expired", "Expires soon": "soon", "No expiry": "none" }[choice]);
  };
  await waitFor(() => expect(found(box)).toEqual([tokens[1]]));

  // What is there without a choice has not expired.
  slow = true;
  await choose("Expired");
  expect(box.queryByRole("list", { name: "Found" })).toBeNull();
  expect(nothing(box)).toBeUndefined();
  answer();
  await waitFor(() => expect(nothing(box)).toBe("Nothing has expired."));

  // That nothing has expired does not mean that nothing will.
  await choose("Expires soon");
  expect(nothing(box)).toBeUndefined();
  answer();
  await waitFor(() => expect(found(box)).toEqual([tokens[0]]));
  expect(nothing(box)).toBeUndefined();

  // Nor is an answer to what was typed before one to what is typed now.
  slow = false;
  await choose("No expiry");
  await user.type(box.getByRole("searchbox", { name: "Find in all vaults" }), "x");
  await waitFor(() => expect(nothing(box)).toBe("No name that matches is without an expiry date."));
  slow = true;
  await user.clear(box.getByRole("searchbox", { name: "Find in all vaults" }));
  await later(200);
  expect(nothing(box)).toBeUndefined();
  answer();
  await waitFor(() => expect(nothing(box)).toBe("Nothing is without an expiry date."));
});

// The choices are of use without a name to look for.
test("the look is offered without anything typed as well, below the vaults, and opens with an empty search", async () => {
  Object.assign(looked, before);
  const { user, box } = await ask("");
  expect(box.getByRole<HTMLInputElement>("searchbox", { name: "Find in all vaults" }).value).toBe("");
  await waitFor(() => expect(found(box)).toHaveLength(6)); // all that the vaults hold
  expect(go.FindInside).toHaveBeenLastCalledWith("", { regex: false, caseSensitive: false }, "");
  expect(go.LookInside).not.toHaveBeenCalled();
  await user.click(box.getByRole("button", { name: "Close" }));

  // It is one row, whatever is typed.
  const offers = () => screen.getAllByRole("button", { name: /^Look inside/ });
  expect(offers().map((b) => b.textContent)).toEqual(["Look inside all vaults"]);
  const vaults = within(screen.getByRole("navigation", { name: "Vaults" })).getAllByRole("button", { name: /^(payments-prod|web-prod|sandbox)$/ });
  expect(vaults).toHaveLength(3);
  for (const vault of vaults) expect(vault.compareDocumentPosition(offers()[0]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  await user.type(screen.getByRole("searchbox", { name: "Find a vault" }), "token");
  expect(offers().map((b) => b.textContent)).toEqual(["Look inside all vaults for token"]);
});

test("there is no look for an address, nor without vaults to look into", async () => {
  go.Vaults.mockResolvedValueOnce([]);
  const user = start();
  const search = await screen.findByRole("searchbox", { name: "Find a vault" });
  await screen.findByText(/No vaults are listed/);
  expect(screen.queryByRole("button", { name: /^Look inside/ })).toBeNull();
  await user.type(search, "token");
  expect(screen.getByRole("button", { name: "Open token by name" })).toBeTruthy();
  expect(screen.queryByRole("button", { name: /^Look inside/ })).toBeNull();
});

test("an address is opened, not looked for", async () => {
  const user = start();
  await screen.findByRole("button", { name: "payments-prod" });
  await user.click(screen.getByRole("searchbox", { name: "Find a vault" }));
  await user.paste("https://payments-prod.vault.azure.net/secrets/db-password");
  expect(screen.getByRole("button", { name: "Open db-password in payments-prod" })).toBeTruthy();
  expect(screen.queryByRole("button", { name: /^Look inside/ })).toBeNull();
});
