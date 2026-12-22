import { act, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, expect, test } from "vitest";
import { Kind, Reason, Verdict, type Comparison } from "./api";
import { moment } from "./format";
import { cancelled, contents, days, go, item, trouble, vault } from "./test/go";
import { open } from "./test/setup";

const token = item(Kind.Secret, "api-token", { expires: days(9), tags: { owner: "payments", note: "<b>ask</b> first" } });

// Two vaults that differ in every way that their lists can tell.
beforeEach(() => {
  contents["payments-prod"] = [
    item(Kind.Secret, "db-password"),
    token,
    item(Kind.Secret, "old-token", { enabled: false }),
    item(Kind.Secret, "smtp-login", { contentType: "text/plain" }),
    item(Kind.Secret, "only-prod"),
    item(Kind.Secret, "pay", { managed: true }),
    item(Kind.Key, "signing"),
    item(Kind.Certificate, "pay"),
  ];
  contents.sandbox = [
    item(Kind.Secret, "db-password"),
    item(Kind.Secret, "api-token"),
    item(Kind.Secret, "old-token"),
    item(Kind.Secret, "smtp-login"),
    item(Kind.Secret, "only-sandbox"),
    item(Kind.Secret, "pay", { managed: true }),
    item(Kind.Key, "only-a-key"),
  ];
});

const box = () => within(screen.getByRole("dialog", { name: /^Compare / }));
const other = () => box().getByRole<HTMLSelectElement>("combobox", { name: "With" });
const compare = () => box().getByRole("button", { name: "Compare" });
const values = () => box().getByRole("button", { name: "Compare values…" });
const rows = () => box().queryAllByRole("row").slice(1).map((r) => [...r.children].map((c) => c.textContent));
const names = () => rows().map((r) => r[0]);
const said = () => box().getByRole("status").textContent;

/** choosing opens a vault and the dialog that compares it. */
async function choosing(name = "payments-prod") {
  const user = await open(name);
  await user.click(await screen.findByRole("button", { name: "Compare secrets with another vault" }));
  return user;
}

/** compared has the lists of payments-prod and of another vault put together. */
async function compared(name = "sandbox") {
  const user = await choosing();
  await user.selectOptions(other(), name);
  await user.click(compare());
  await waitFor(() => expect(rows().length).toBeGreaterThan(0));
  return user;
}

/** answer is what Go would say about the values, with other words for some names. */
async function answer(told: Record<string, Verdict>, more: Partial<Comparison> = {}): Promise<Comparison> {
  const real = (await go.CompareValues.getMockImplementation()!("payments-prod", "sandbox"))!;
  return { ...real, rows: real.rows!.map((r) => ({ ...r, values: told[r.name] ?? r.values })), ...more };
}

test("two vaults stand side by side, with one row for each name", async () => {
  const user = await choosing();
  expect(screen.getByRole("dialog", { name: "Compare payments-prod with another vault" })).toBeTruthy();
  // Secrets only, and the window says so where it offers this.
  expect(box().getByText(/Keys and certificates are not compared/).textContent).toMatch(/lists of both vaults.*names, dates and tags.*no value/);
  // A vault is not compared with itself.
  expect([...other().options].map((o) => o.text)).toEqual(["Choose a vault", "sandbox", "web-prod"]);
  await user.click(compare());
  expect(other().validity.valid).toBe(false);
  expect(go.Compare).not.toHaveBeenCalled();

  await user.selectOptions(other(), "sandbox");
  expect(box().getByText("Development").parentElement!.textContent).toBe("Development / rg-sandbox / westeurope");
  expect(go.Compare).not.toHaveBeenCalled(); // choosing is not asking
  await user.click(compare());
  await waitFor(() => expect(rows().length).toBe(7));
  expect(go.Compare).toHaveBeenCalledExactlyOnceWith("payments-prod", "sandbox");
  expect(box().getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Name", "payments-prod", "sandbox"]);
  // Where the lists differ, each side says what it has. Keys and certificates are no rows.
  expect(rows()).toEqual([
    ["api-token", `Expires ${moment(token.expires)}\nowner: payments, note: <b>ask</b> first`, "No expiry\nNo tags"],
    ["db-password", "There", "There"],
    ["old-token", "Disabled", "Enabled"],
    ["only-prod", "There", "Not there"],
    ["only-sandbox", "Not there", "There"],
    ["pay", "There", "There"],
    ["smtp-login", "text/plain", "No content type"],
  ]);
  expect(said()).toBe("5 secrets are in both vaults, 1 only in payments-prod and 1 only in sandbox.");
  // Text from a vault is never markup.
  expect(screen.getByRole("dialog").querySelector("b")).toBeNull();
  // No value was read for this, and nobody was asked anything.
  expect(go.CompareValues).not.toHaveBeenCalled();
  expect(go.Reveal).not.toHaveBeenCalled();
  expect(go.Copy).not.toHaveBeenCalled();
});

test("a date that is over is called so, and few secrets are counted in plain words", async () => {
  contents["payments-prod"] = [item(Kind.Secret, "a", { expires: days(-3) })];
  contents.sandbox = [item(Kind.Secret, "a", { expires: days(3) })];
  const user = await compared();
  expect(rows()).toEqual([["a", `Expired ${moment(contents["payments-prod"][0].expires)}`, `Expires ${moment(contents.sandbox[0].expires)}`]]);
  expect(said()).toBe("1 secret is in both vaults, none only in payments-prod and none only in sandbox.");
  // Nothing to copy, and nothing to find in an empty vault.
  expect(box().queryByRole("button", { name: /^Copy / })).toBeNull();
  await user.selectOptions(other(), "web-prod");
  contents["payments-prod"] = [];
  contents["web-prod"] = [];
  await user.click(compare());
  await waitFor(() => expect(said()).toBe("Neither vault has a secret."));
  expect(box().queryByRole("table")).toBeNull();
  expect(box().queryByRole("checkbox", { name: "Only differences" })).toBeNull();
  expect(box().queryByRole("button", { name: "Compare values…" })).toBeNull();
});

test("a filter leaves only the differences", async () => {
  const user = await compared();
  await user.click(box().getByRole("checkbox", { name: "Only differences" }));
  expect(names()).toEqual(["api-token", "old-token", "only-prod", "only-sandbox", "smtp-login"]);
  // A value that differs is a difference, and one that nobody knows is none.
  contents.sandbox = contents.sandbox.map((i) => (i.name === "smtp-login" ? { ...i, contentType: "text/plain" } : i));
  go.CompareValues.mockImplementationOnce(() => answer({ "db-password": Verdict.Different }) as never);
  await user.click(values());
  await waitFor(() => expect(names()).toEqual(["api-token", "db-password", "old-token", "only-prod", "only-sandbox"]));
  await user.click(box().getByRole("checkbox", { name: "Only differences" }));
  expect(names()).toHaveLength(7);

  // With nothing left, the window says why the table is gone.
  contents.sandbox = contents["payments-prod"];
  await user.click(compare());
  await waitFor(() => expect(said()).toBe("6 secrets are in both vaults, none only in payments-prod and none only in sandbox."));
  await user.click(box().getByRole("checkbox", { name: "Only differences" }));
  expect(box().queryByRole("table")).toBeNull();
  expect(box().getByText("Nothing that was compared differs.")).toBeTruthy();
});

test("values are compared when somebody asks for it, and nobody sees one", async () => {
  const user = await compared();
  expect(box().getByText(/only read when you ask for it/).textContent).toMatch(/whether the two are the same.*never shown/);
  expect(go.CompareValues).not.toHaveBeenCalled();
  go.CompareValues.mockImplementationOnce(() => answer({ "api-token": Verdict.Different }) as never);
  await user.click(values());
  await waitFor(() => expect(box().getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Name", "payments-prod", "sandbox", "Values"]));
  expect(go.CompareValues).toHaveBeenCalledExactlyOnceWith("payments-prod", "sandbox");
  expect(rows().map((r) => [r[0], r[3]])).toEqual([
    ["api-token", "Different"],
    ["db-password", "Same"],
    ["old-token", "Not compared: disabled in payments-prod"],
    ["only-prod", ""],
    ["only-sandbox", ""],
    ["pay", "Not compared: it belongs to a certificate"],
    ["smtp-login", "Same"],
  ]);
  expect(said()).toBe("5 secrets are in both vaults, 1 only in payments-prod and 1 only in sandbox.Values: 2 the same, 1 different, 2 not compared.");
  expect(box().queryByRole("alert")).toBeNull();
  expect(go.Reveal).not.toHaveBeenCalled();
  expect(screen.getByRole("dialog").textContent).not.toContain("value of");

  // Go says why it has not compared a pair. Where that is, the window knows from the lists.
  contents["payments-prod"] = contents["payments-prod"].map((i) => ({ ...i, enabled: i.name !== "db-password" && i.name !== "old-token" }));
  contents.sandbox = contents.sandbox.map((i) => ({ ...i, enabled: i.name !== "db-password" && i.name !== "smtp-login" }));
  go.CompareValues.mockImplementationOnce(() => answer({ "api-token": Verdict.Off, pay: Verdict.Gone }) as never);
  await user.click(values());
  await waitFor(() => expect(rows()[0][3]).toBe("Not compared: disabled by now"));
  expect(rows().map((r) => r[3])).toEqual([
    "Not compared: disabled by now",
    "Not compared: disabled in both vaults",
    "Not compared: disabled in payments-prod",
    "",
    "",
    "Not compared: it is not in both vaults any more",
    "Not compared: disabled in sandbox",
  ]);
  expect(said()).toMatch(/Values: none the same, none different, 5 not compared\.$/);
});

test("a comparison of values says how far it is, and people can stop it", async () => {
  const user = await compared();
  let done!: (c: Comparison | null) => void;
  go.CompareValues.mockImplementationOnce(() => new Promise((resolve) => (done = resolve)) as never);
  go.Comparing.mockResolvedValue({ done: 3, of: 40 });
  await user.click(values());
  await user.click(values()); // once is enough
  await user.click(compare()); // and the lists are not read meanwhile
  expect(go.CompareValues).toHaveBeenCalledTimes(1);
  expect(go.Compare).toHaveBeenCalledTimes(1);
  expect(said()).toBe("Comparing the values…");
  expect(await box().findByText("3 of 40 so far.")).toBeTruthy();
  expect(other().closest("fieldset")!.disabled).toBe(true);
  // Reading changes nothing, so the window gives up on it like on any read.
  await user.click(box().getByRole("button", { name: "Stop" }));
  expect(cancelled).toContain("CompareValues");
  expect(said()).toMatch(/You have stopped it, so there is nothing to say about the values\.$/);
  expect(box().queryByText("3 of 40 so far.")).toBeNull();
  expect(box().queryByRole("button", { name: "Stop" })).toBeNull();
  expect(box().queryByRole("alert")).toBeNull(); // and that is no trouble
  // What comes after that is about nothing that the window shows.
  await act(async () => done(await answer({})));
  expect(box().getAllByRole("columnheader")).toHaveLength(3);
  expect(names()).toHaveLength(7);
  // A no leaves everything as it is, too.
  go.CompareValues.mockResolvedValueOnce(null);
  await user.click(values());
  await waitFor(() => expect(go.CompareValues).toHaveBeenCalledTimes(2));
  await waitFor(() => expect(said()).toBe("5 secrets are in both vaults, 1 only in payments-prod and 1 only in sandbox."));
  expect(box().getAllByRole("columnheader")).toHaveLength(3);
  expect(box().queryByRole("alert")).toBeNull();
});

test("if the reading stops, the rows that were not compared say so", async () => {
  const user = await compared();
  go.CompareValues.mockImplementationOnce(
    () => answer({ "db-password": Verdict.$zero, "smtp-login": Verdict.$zero }, { failed: "db-password", vault: "sandbox", problem: trouble(Reason.NoRole).cause as never }) as never,
  );
  await user.click(values());
  await waitFor(() => expect(said()).toMatch(/Values: 1 the same, none different, 4 not compared\. It stopped at db-password in sandbox\.$/));
  expect(rows().map((r) => [r[0], r[3]])).toEqual([
    ["api-token", "Same"],
    ["db-password", "Not compared"],
    ["old-token", "Not compared: disabled in payments-prod"],
    ["only-prod", ""],
    ["only-sandbox", ""],
    ["pay", "Not compared: it belongs to a certificate"],
    ["smtp-login", "Not compared"],
  ]);
  // The trouble with the vault is told once, with what it takes to read values there.
  expect(box().getAllByRole("alert")).toHaveLength(1);
  expect(box().getByRole("alert").textContent).toMatch(/You don't have access to this.*Ask someone who manages it for the role Key Vault Secrets User\./);

  // Whoever has signed in to something else has no trouble with a vault.
  go.CompareValues.mockImplementationOnce(
    () => answer({ "db-password": Verdict.$zero, "smtp-login": Verdict.$zero }, { problem: trouble(Reason.Other, { message: "you have signed in to something else meanwhile" }).cause as never }) as never,
  );
  await user.click(values());
  await waitFor(() => expect(said()).toMatch(/4 not compared\. It stopped\.$/));
  expect(box().getByRole("alert").textContent).toContain("You have signed in to something else meanwhile");
});

// What Go has said about the values is about the moment when it read them. Once
// they are read again, nothing of that stays next to what the new reading says.
test("what was said about the values goes when the vaults are read again", async () => {
  const user = await compared();
  await user.click(box().getByRole("checkbox", { name: "Only differences" }));
  const lists = "5 secrets are in both vaults, 1 only in payments-prod and 1 only in sandbox.";
  // The lists say the same about db-password, so it only differs if its values are known to.
  const told = async () => {
    go.CompareValues.mockImplementationOnce(
      () => answer({ "db-password": Verdict.Different, "smtp-login": Verdict.$zero }, { failed: "smtp-login", vault: "sandbox", problem: trouble(Reason.NoRole).cause as never }) as never,
    );
    await user.click(values());
    await waitFor(() => expect(said()).toBe(lists + "Values: 1 the same, 1 different, 3 not compared. It stopped at smtp-login in sandbox."));
    expect(box().getAllByRole("columnheader")).toHaveLength(4);
    expect(names()).toContain("db-password");
    expect(box().getByRole("alert").textContent).toContain("You don't have access to this");
  };
  const nothing = (alerts: number) => {
    expect(box().getAllByRole("columnheader")).toHaveLength(3);
    expect(said()).not.toContain("Values:");
    expect(names()).toEqual(["api-token", "old-token", "only-prod", "only-sandbox", "smtp-login"]);
    expect(box().queryAllByRole("alert")).toHaveLength(alerts);
  };

  // While they are read,
  await told();
  go.CompareValues.mockImplementationOnce(() => new Promise(() => {}) as never);
  await user.click(values());
  expect(said()).toBe("Comparing the values…");
  nothing(0);
  // after somebody has stopped that,
  await user.click(box().getByRole("button", { name: "Stop" }));
  expect(said()).toBe(lists + "You have stopped it, so there is nothing to say about the values.");
  nothing(0);
  // after it has failed,
  await told();
  go.CompareValues.mockImplementationOnce(() => Promise.reject(trouble(Reason.Throttled)) as never);
  await user.click(values());
  await waitFor(() => expect(box().getByRole("alert").textContent).toContain("Azure asks you to slow down"));
  expect(said()).toBe(lists);
  nothing(1);
  // after a no to Go's question,
  await told();
  go.CompareValues.mockResolvedValueOnce(null);
  await user.click(values());
  await waitFor(() => expect(said()).toBe(lists));
  nothing(0);
  // and while the lists are read once more.
  await told();
  go.Compare.mockImplementationOnce(() => new Promise(() => {}) as never);
  await user.click(compare());
  expect(said()).toBe("Reading the lists of both vaults…");
  nothing(0);
});

// A copy changes what a vault has, and the lists are read again after it. That
// cannot be while something is read: the rows of before would come back.
test("nothing is copied while the vaults are read", async () => {
  const user = await compared();
  const copy = () => box().getByRole("button", { name: "Copy 1 to sandbox…" });
  const copying = () => screen.queryByRole("dialog", { name: /^Copy 1 secret/ });
  expect(copy().getAttribute("aria-disabled")).toBe("false");

  let done!: (c: Comparison | null) => void;
  go.CompareValues.mockImplementationOnce(() => new Promise((resolve) => (done = resolve)) as never);
  await user.click(values());
  expect(copy().getAttribute("aria-disabled")).toBe("true");
  await user.click(copy());
  expect(copying()).toBeNull();
  await act(async () => done(await answer({})));
  expect(copy().getAttribute("aria-disabled")).toBe("false");

  go.Compare.mockImplementationOnce(() => new Promise((resolve) => (done = resolve)) as never);
  await user.click(compare());
  expect(copy().getAttribute("aria-disabled")).toBe("true");
  await user.click(copy());
  expect(copying()).toBeNull();
  await act(async () => done((await go.Compare.getMockImplementation()!("payments-prod", "sandbox"))!));
  await user.click(copy());
  expect(copying()).toBeTruthy();
});

test("a vault that does not show its list is named, and nothing is compared", async () => {
  const user = await choosing();
  await user.selectOptions(other(), "sandbox");
  go.Compare.mockResolvedValueOnce({ rows: null, failed: "", vault: "sandbox", problem: trouble(Reason.Firewall).cause as never });
  await user.click(compare());
  await waitFor(() => expect(said()).toBe("Nothing was compared, because sandbox did not show its list."));
  expect(box().getByRole("alert").textContent).toMatch(/firewall keeps you out/);
  expect(box().queryByRole("table")).toBeNull();
  go.Compare.mockResolvedValueOnce({ rows: null, failed: "", vault: "payments-prod", problem: trouble(Reason.Unreachable).cause as never });
  await user.click(compare());
  await waitFor(() => expect(said()).toBe("Nothing was compared, because payments-prod did not show its list."));
  expect(box().getByRole("alert").textContent).toMatch(/No answer from payments-prod/);
  // What Go refuses as a whole, such as a vault that the window may not reach.
  go.Compare.mockRejectedValueOnce(trouble(Reason.Other, { message: "you have not opened sandbox yet" }));
  await user.click(compare());
  await waitFor(() => expect(box().getByRole("alert").textContent).toContain("You have not opened sandbox yet"));
  expect(said()).toBe("");
  // That was about sandbox, and says nothing about another vault.
  await user.selectOptions(other(), "web-prod");
  expect(box().queryByRole("alert")).toBeNull();
  await user.selectOptions(other(), "sandbox");
  // Then it works, and nothing of that is left.
  await user.click(compare());
  await waitFor(() => expect(rows()).toHaveLength(7));
  expect(box().queryByRole("alert")).toBeNull();

  // The same if it is the comparison of values that finds a vault closed.
  go.CompareValues.mockResolvedValueOnce({ rows: null, failed: "", vault: "sandbox", problem: trouble(Reason.NoRole).cause as never });
  await user.click(values());
  await waitFor(() => expect(said()).toBe("Nothing was compared, because sandbox did not show its list."));
  expect(box().getByRole("alert").textContent).toMatch(/Ask someone who manages it for the role Key Vault Secrets User, or Key Vault Reader if you only need the names\./);
  go.CompareValues.mockRejectedValueOnce(trouble(Reason.Other, { message: "there is another question to answer first" }));
  await user.click(compare());
  await waitFor(() => expect(rows()).toHaveLength(7));
  await user.click(values());
  await waitFor(() => expect(box().getByRole("alert").textContent).toContain("There is another question to answer first"));
  expect(rows()).toHaveLength(7); // the lists are still true
  // What is read next has nothing to do with that.
  go.Compare.mockImplementationOnce(() => new Promise(() => {}) as never);
  await user.click(compare());
  expect(said()).toBe("Reading the lists of both vaults…");
  expect(box().queryByRole("alert")).toBeNull();
});

test("what is missing can be copied over, in either direction", async () => {
  contents["payments-prod"].push(item(Kind.Secret, "only-prod-too", { enabled: false }), item(Kind.Secret, "tls", { managed: true }));
  const user = await compared();
  // Go asks before it copies, in the dialog that copies. A certificate's secret is not offered.
  await user.click(box().getByRole("button", { name: "Copy 2 to sandbox…" }));
  const there = within(screen.getByRole("dialog", { name: "Copy 2 secrets from payments-prod" }));
  expect(there.getByText(/each secret that only payments-prod has/)).toBeTruthy();
  expect(there.getByRole<HTMLSelectElement>("combobox", { name: "To" }).value).toBe("sandbox");
  expect(go.CopySecrets).not.toHaveBeenCalled();
  await user.click(there.getByRole("button", { name: "Copy" }));
  expect(go.CopySecrets).toHaveBeenCalledExactlyOnceWith("payments-prod", ["only-prod", "only-prod-too"], "sandbox", "");
  await there.findByText("2 secrets were copied to sandbox.");
  await user.click(there.getByRole("button", { name: "Done" }));
  // The lists are read again, and say what the two vaults have now.
  await waitFor(() => expect(rows().find((r) => r[0] === "only-prod")).toEqual(["only-prod", "There", "There"]));
  expect(go.Compare).toHaveBeenCalledTimes(2);
  expect(box().queryByRole("button", { name: /to sandbox…$/ })).toBeNull();

  await user.click(box().getByRole("button", { name: "Copy 1 to payments-prod…" }));
  const here = within(screen.getByRole("dialog", { name: "Copy 1 secret from sandbox" }));
  expect(here.getByRole<HTMLSelectElement>("combobox", { name: "To" }).value).toBe("payments-prod");
  await user.click(here.getByRole("button", { name: "Copy" }));
  expect(go.CopySecrets).toHaveBeenLastCalledWith("sandbox", ["only-sandbox"], "payments-prod", "");
  await here.findByText("1 secret was copied to payments-prod.");
  await user.click(here.getByRole("button", { name: "Done" }));
  await waitFor(() => expect(said()).toBe("8 secrets are in both vaults, 1 only in payments-prod and none only in sandbox."));
  expect(box().queryByRole("button", { name: /^Copy / })).toBeNull();
  // The vault behind the dialog shows what it has got.
  await user.click(box().getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(await screen.findByRole("row", { name: /^only-sandbox/ })).toBeTruthy();
});

// Go copies only to a vault that Azure lists, so nothing else is offered.
test("nothing is offered to copy into a vault that Azure does not list", async () => {
  go.Settings.mockResolvedValue({ ...(await go.Settings.getMockImplementation()!()), pins: ["build-agents"] });
  contents["build-agents"] = [item(Kind.Secret, "db-password"), item(Kind.Secret, "agent-token")];
  const user = await choosing("build-agents");
  await user.selectOptions(other(), "sandbox");
  await user.click(compare());
  await waitFor(() => expect(said()).toBe("1 secret is in both vaults, 1 only in build-agents and 5 only in sandbox."));
  expect(box().getAllByRole("button", { name: /^Copy / }).map((b) => b.textContent)).toEqual(["Copy 1 to sandbox…"]);
});

// A tab is in lower case, whatever Azure calls the vault.
test("the vault that is open is offered under the name that Azure has for it", async () => {
  go.Vaults.mockResolvedValue([vault("Payments-Prod", "Production"), vault("sandbox", "Development")]);
  const user = await choosing("Payments-Prod");
  expect([...other().options].map((o) => o.text)).toEqual(["Choose a vault", "sandbox"]);
  await user.selectOptions(other(), "sandbox");
  await user.click(compare());
  await user.click(await box().findByRole("button", { name: "Copy 1 to payments-prod…" }));
  const there = within(screen.getByRole("dialog", { name: "Copy 1 secret from sandbox" }));
  expect(there.getByRole<HTMLSelectElement>("combobox", { name: "To" }).value).toBe("Payments-Prod");
  expect(there.getByText("Production")).toBeTruthy(); // what Azure says about the vault that is chosen
  go.CopySecrets.mockResolvedValueOnce({ created: ["only-sandbox"], skipped: null, deleted: null, left: null, missing: null, rest: null, failed: "", vault: "", problem: null });
  await user.click(there.getByRole("button", { name: "Copy" }));
  expect(go.CopySecrets).toHaveBeenCalledExactlyOnceWith("sandbox", ["only-sandbox"], "Payments-Prod", "");
});

// The vault behind the dialog is told by its tab, which is in lower case. Each copy is one more thing for it to read.
test("the open vault is read again after each copy into it, also under the name that Azure has for it", async () => {
  go.Vaults.mockResolvedValue([vault("Payments-Prod", "Production"), vault("sandbox", "Development")]);
  const user = await choosing("Payments-Prod");
  await user.selectOptions(other(), "sandbox");
  await user.click(compare());
  const reads = () => go.Items.mock.calls.filter(([name]) => name === "payments-prod").length;
  for (const name of ["only-sandbox", "newer"]) {
    const before = reads();
    await user.click(await box().findByRole("button", { name: "Copy 1 to payments-prod…" }));
    const there = within(screen.getByRole("dialog", { name: "Copy 1 secret from sandbox" }));
    go.CopySecrets.mockImplementationOnce(async () => {
      contents["payments-prod"] = [...contents["payments-prod"], item(Kind.Secret, name)];
      // By the time that the lists are read again, sandbox has one more to copy.
      if (name === "only-sandbox") contents.sandbox = [...contents.sandbox, item(Kind.Secret, "newer")];
      return { created: [name], skipped: null, deleted: null, left: null, missing: null, rest: null, failed: "", vault: "", problem: null };
    });
    await user.click(there.getByRole("button", { name: "Copy" }));
    await there.findByText("1 secret was copied to Payments-Prod.");
    await user.click(there.getByRole("button", { name: "Done" }));
    await waitFor(() => expect(reads(), name).toBeGreaterThan(before));
  }
  expect(go.CopySecrets).toHaveBeenCalledTimes(2);
  await user.click(box().getByRole("button", { name: "Close" }));
  expect(await screen.findByRole("row", { name: /^only-sandbox/ })).toBeTruthy();
  expect(await screen.findByRole("row", { name: /^newer/ })).toBeTruthy();
});

test("another vault is another comparison", async () => {
  const user = await compared();
  go.CompareValues.mockImplementationOnce(() => answer({}) as never);
  await user.click(values());
  await waitFor(() => expect(box().getAllByRole("columnheader")).toHaveLength(4));
  await user.selectOptions(other(), "web-prod");
  expect(box().queryByRole("table")).toBeNull();
  expect(said()).toBe("");
  expect(go.Compare).toHaveBeenCalledTimes(1);
  await user.click(compare());
  await waitFor(() => expect(names()).toContain("cookie-key"));
  expect(go.Compare).toHaveBeenLastCalledWith("payments-prod", "web-prod");
  // Reading the lists again forgets what was said about the values: they may be others by now.
  expect(box().getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Name", "payments-prod", "web-prod"]);
});

test("closing the dialog gives up on what is being read", async () => {
  const user = await choosing();
  await user.selectOptions(other(), "sandbox");
  go.Compare.mockImplementationOnce(() => new Promise(() => {}) as never);
  await user.click(compare());
  expect(said()).toBe("Reading the lists of both vaults…");
  await user.click(box().getByRole("button", { name: "Cancel" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(cancelled).toEqual(["Compare"]);

  await user.click(screen.getByRole("button", { name: "Compare secrets with another vault" }));
  await user.selectOptions(other(), "sandbox");
  await user.click(compare());
  await waitFor(() => expect(rows()).toHaveLength(7));
  go.CompareValues.mockImplementationOnce(() => new Promise(() => {}) as never);
  await user.click(values());
  await user.click(box().getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(cancelled).toEqual(["Compare", "CompareValues"]);
});

// A vault that Azure does not list opens when Go says yes to it, and that can be while values are read in another tab.
test("a comparison that runs stays in sight when another vault opens meanwhile", async () => {
  go.Settings.mockResolvedValue({ ...(await go.Settings()), pins: ["build-agents"] });
  let allow!: (yes: boolean) => void;
  go.AllowVault.mockImplementationOnce(() => new Promise((resolve) => (allow = resolve)) as never);
  const user = await open("payments-prod");
  await user.click(screen.getByRole("button", { name: "build-agents" }));
  await user.click(await screen.findByRole("button", { name: "Compare secrets with another vault" }));
  await user.selectOptions(other(), "sandbox");
  await user.click(compare());
  await waitFor(() => expect(rows()).toHaveLength(7));
  let done!: (c: Comparison) => void;
  go.CompareValues.mockImplementationOnce(() => new Promise((resolve) => (done = resolve)) as never);
  await user.click(values());
  await act(async () => allow(true));
  expect(screen.getByRole("tab", { name: "build-agents, not looked at yet" }).getAttribute("aria-selected")).toBe("false"); // it waits there
  expect(said()).toBe("Comparing the values…");
  expect(box().getByRole("button", { name: "Stop" })).toBeTruthy();
  expect(cancelled).not.toContain("CompareValues");
  // Somebody has said yes to the reading of these, and gets to hear what came of it.
  await act(async () => done(await answer({ "api-token": Verdict.Different })));
  expect(said()).toMatch(/Values: 2 the same, 1 different, 2 not compared\.$/);
  await user.click(box().getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("dialog")).toBeNull();
});

test("a vault that refuses everything has nothing to compare", async () => {
  go.Items.mockRejectedValue(trouble(Reason.NoRole));
  await open("payments-prod");
  await screen.findByText("You don't have access to this");
  expect(screen.queryByRole("button", { name: "Compare secrets with another vault" })).toBeNull();
});
