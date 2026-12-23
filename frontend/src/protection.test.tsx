import { act, screen, waitFor, within } from "@testing-library/react";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, test } from "vitest";
import { Reach, Reason, Setting, type Protection } from "./api";
import * as Icon from "./icons";
import { go, trouble, vault } from "./test/go";
import { open, start } from "./test/setup";

const good: Protection = { softDelete: Setting.On, days: 90, purgeProtection: true, roles: true, reach: Reach.Private, addresses: 0, subnets: 0, trusted: false };
const look = async (name = "payments-prod") => {
  const user = await open(name);
  await user.click(screen.getByRole("button", { name: `How ${name} is protected` }));
  return { user, dialog: within(await screen.findByRole("dialog", { name: `How ${name} is protected` })) };
};
type Dialog = ReturnType<typeof within>;
const advice = (dialog: Dialog) => dialog.queryAllByRole("button", { name: /^What Microsoft advises/ }).map((b) => b.getAttribute("aria-label"));
const signs = Object.fromEntries(Object.entries({ good: Icon.Check, advice: Icon.Warning, unknown: Icon.Unknown }).map(([state, icon]) => [renderToStaticMarkup(createElement(icon)), state]));
/** lines are what the dialog says: about what, whether that is as advised, and in which words. Its sign has to say the same. */
const lines = (dialog: Dialog) =>
  dialog.queryAllByRole("listitem").map((part) => {
    expect(signs[part.querySelector("svg")!.outerHTML]).toBe(part.getAttribute("data-state"));
    return [part.querySelector("b")!.textContent, part.getAttribute("data-state"), part.querySelector("span")!.textContent];
  });
const said = async (dialog: Dialog) => {
  await dialog.findAllByRole("listitem");
  return lines(dialog);
};

test("an open vault says how it is protected, and where Microsoft advises something else", async () => {
  go.Protection.mockResolvedValue({ ...good, softDelete: Setting.Off, days: 0, purgeProtection: false, roles: false, reach: Reach.Internet });
  const { user, dialog } = await look();
  expect(go.Protection).toHaveBeenCalledExactlyOnceWith("payments-prod");
  expect(await said(dialog)).toEqual([
    ["Deleted items", "advice", "What is deleted is gone at once, unless somebody has a backup of it."],
    ["Purging", "advice", "There is nothing to keep from a purge without soft delete."],
    ["Who gets in", "advice", "Access policies say who may read and change what is in it. Whoever may change the vault's settings can give themselves access to what is in it."],
    ["Network", "advice", "The whole internet can reach it. Only the sign-in and the rights that Azure checks keep others out."],
  ]);
  for (const [name, topic] of [
    ["deleted items", "softDelete"],
    ["purging", "purgeProtection"],
    ["who gets in", "roles"],
    ["the network", "network"],
  ]) {
    await user.click(dialog.getByRole("button", { name: `What Microsoft advises on ${name}` }));
    expect(go.OpenAdvice).toHaveBeenLastCalledWith(topic);
  }
  expect(go.OpenAdvice).toHaveBeenCalledTimes(4);
  // A check is about the setting, and Strongroom offers to change none of it.
  expect(dialog.getByText("A check means that the setting is as Microsoft advises. Strongroom does not look at who holds a role or how wide a rule is, and it changes none of this.")).toBeTruthy();
  const all = ["What Microsoft advises", "What Microsoft advises", "What Microsoft advises", "What Microsoft advises", "Open in the Azure portal", "Close"];
  expect(dialog.getAllByRole("button").map((b) => b.textContent)).toEqual(all);
  await user.click(dialog.getByRole("button", { name: "Open in the Azure portal" }));
  expect(go.OpenPortal).toHaveBeenLastCalledWith("payments-prod", "", "");
  await user.click(dialog.getByRole("button", { name: "Close" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.GrantAccess).not.toHaveBeenCalled();
  expect(go.AllowAddress).not.toHaveBeenCalled();
});

test("a vault that is set up as Microsoft advises has nothing to read about", async () => {
  const { dialog } = await look();
  expect(await said(dialog)).toEqual([
    ["Deleted items", "good", "What is deleted can be brought back for 90 days."],
    ["Purging", "good", "Nobody can purge what is deleted before its days are over."],
    ["Who gets in", "good", "Azure roles say who may read and change what is in it."],
    ["Network", "good", "It takes nothing from the internet. Only private endpoints reach it."],
  ]);
  expect(advice(dialog)).toEqual([]);
  expect(dialog.queryByRole("alert")).toBeNull();
});

// The keyboard is on the first button when a dialog opens. Return there must not open a browser.
test("the keyboard starts on Close", async () => {
  const { user, dialog } = await look();
  await said(dialog);
  expect(document.activeElement).toBe(dialog.getByRole("button", { name: "Close" }));
  await user.keyboard("{Enter}");
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(go.OpenPortal).not.toHaveBeenCalled();
});

test("the vault says what gets past its firewall, in words that fit the number", async () => {
  const others = "Private endpoints get in as well";
  for (const [addresses, subnets, trusted, text] of [
    [2, 1, true, `Its firewall lets in what it lists: 2 rules for addresses and 1 subnet. ${others}, and so do the Microsoft services that Azure trusts.`],
    [1, 3, false, `Its firewall lets in what it lists: 1 rule for addresses and 3 subnets. ${others}.`],
    [0, 0, false, `Its firewall lets in what it lists: no rule for addresses and no subnet. ${others}.`],
  ] as const) {
    go.Protection.mockResolvedValue({ ...good, days: 7, reach: Reach.Chosen, addresses, subnets, trusted });
    const { user, dialog } = await look();
    expect((await said(dialog)).at(-1)).toEqual(["Network", "good", text]);
    expect(lines(dialog)[0]).toEqual(["Deleted items", "good", "What is deleted can be brought back for 7 days."]);
    expect(advice(dialog)).toEqual([]);
    await user.click(dialog.getByRole("button", { name: "Close" }));
    document.body.replaceChildren();
  }
  // Without a firewall, the services that Azure trusts are let in like everybody.
  go.Protection.mockResolvedValue({ ...good, days: 1, trusted: true });
  const { dialog } = await look();
  expect((await said(dialog)).at(-1)).toEqual(["Network", "good", "It takes nothing from the internet. Private endpoints reach it, and so do the Microsoft services that Azure trusts."]);
  expect(lines(dialog)[0]).toEqual(["Deleted items", "good", "What is deleted can be brought back for 1 day."]);
});

test("what Azure leaves out, or says in words that Strongroom does not know, is called neither good nor bad", async () => {
  const perimeter = "A network security perimeter says what reaches it. Strongroom does not read its rules.";
  for (const [answer, network, purging] of [
    [{ softDelete: Setting.Unsaid, days: 0, purgeProtection: false, reach: Reach.Perimeter }, perimeter, ["Purging", "advice", "Purge protection is off. With it, nobody could purge what is deleted before its days are over."]],
    [{ softDelete: Setting.Unsaid, days: 0, reach: Reach.$zero }, "Azure says something about this that Strongroom does not know.", ["Purging", "good", "Nobody can purge what is deleted before its days are over."]],
  ] as const) {
    go.Protection.mockResolvedValue({ ...good, ...answer });
    const { user, dialog } = await look();
    expect(await said(dialog)).toEqual([["Deleted items", "unknown", "Azure does not say whether what is deleted can be brought back."], purging, ["Who gets in", "good", "Azure roles say who may read and change what is in it."], ["Network", "unknown", network]]);
    expect(advice(dialog)).toEqual(purging[1] === "advice" ? ["What Microsoft advises on purging"] : []);
    await user.click(dialog.getByRole("button", { name: "Close" }));
    document.body.replaceChildren();
  }
  // With soft delete on, a purge is what takes away the days that it gives.
  go.Protection.mockResolvedValue({ ...good, purgeProtection: false });
  const { dialog } = await look();
  expect((await said(dialog))[1]).toEqual(["Purging", "advice", "Whoever has the right can purge what is deleted at once. Purge protection would keep it for all of its days."]);
});

// Azure's management answers here, not the vault, so nothing is said about the vault that only the vault could say.
test("an answer that does not come says what Azure said, and nothing about access to the secrets", async () => {
  for (const [reason, title, text, never] of [
    [Reason.NotAllowed, "You may not read how this vault is set up", "That takes a role such as Reader on the vault. What you may do with what is in it is another matter.", /change who can use/],
    [Reason.Unreachable, "No answer from Azure", "Check your connection, then try again.", /payments-prod\.|vault's name/],
    [Reason.Throttled, "Azure asks you to slow down", "Azure is getting too many requests. Wait a few seconds, then try again.", /The vault is getting/],
    [Reason.NotFound, "Azure does not know this vault any more", "Somebody may have deleted or moved it.", /Refresh the vault/],
  ] as const) {
    go.Protection.mockRejectedValue(trouble(reason, { message: `azure said ${reason}` }));
    const { user, dialog } = await look();
    const alert = within(await dialog.findByRole("alert"));
    expect(alert.getByText(title)).toBeTruthy();
    expect(alert.getByText(text)).toBeTruthy();
    expect(alert.queryByText(never)).toBeNull();
    // Azure's own words are there for whoever wants them, and it can be asked again.
    expect(alert.getByText(`azure said ${reason}`)).toBeTruthy();
    expect(alert.getByRole("button", { name: "Try again" })).toBeTruthy();
    expect(dialog.queryByRole("button", { name: /access|address/i })).toBeNull();
    expect(lines(dialog)).toEqual([]);
    await user.click(dialog.getByRole("button", { name: "Close" }));
    document.body.replaceChildren();
  }
});

test("until Azure has answered, the dialog says that it is asking, and calls nothing good or bad", async () => {
  let answer!: (p: Protection) => void;
  go.Protection.mockReturnValue(new Promise<Protection>((resolve) => (answer = resolve)) as never);
  const { dialog } = await look();
  expect(dialog.getByText("Asking Azure…")).toBeTruthy();
  expect(lines(dialog)).toEqual([]);
  await act(async () => answer(good));
  expect((await said(dialog)).length).toBe(4);
  expect(dialog.queryByText("Asking Azure…")).toBeNull();
});

test("an answer that does not come can be asked for again", async () => {
  let answer!: (p: Protection) => void;
  go.Protection.mockRejectedValueOnce(trouble(Reason.Unreachable));
  go.Protection.mockReturnValueOnce(new Promise<Protection>((resolve) => (answer = resolve)) as never);
  const { user, dialog } = await look();
  await user.click(await dialog.findByRole("button", { name: "Try again" }));
  // What did not work is not on show while Azure is asked once more.
  expect(await dialog.findByText("Asking Azure…")).toBeTruthy();
  expect(dialog.queryByRole("alert")).toBeNull();
  await act(async () => answer(good));
  expect((await said(dialog)).length).toBe(4);
  expect(go.Protection).toHaveBeenCalledTimes(2);
  expect(dialog.queryByRole("alert")).toBeNull();
  // The button that had the keyboard is gone, so Close has it.
  expect(document.activeElement).toBe(dialog.getByRole("button", { name: "Close" }));
});

test("advice that cannot be opened says why", async () => {
  go.Protection.mockResolvedValue({ ...good, roles: false });
  go.OpenAdvice.mockRejectedValue(trouble(Reason.Other, { message: "no browser found" }));
  const { user, dialog } = await look();
  await user.click(await dialog.findByRole("button", { name: "What Microsoft advises on who gets in" }));
  expect(await dialog.findByText(/no browser found/i)).toBeTruthy();
  // The same goes for the portal.
  go.OpenPortal.mockRejectedValue(trouble(Reason.Other, { message: "no portal either" }));
  await user.click(dialog.getByRole("button", { name: "Open in the Azure portal" }));
  expect(await dialog.findByText(/no portal either/i)).toBeTruthy();
  expect(dialog.queryByText(/no browser found/i)).toBeNull();
  // What opens after all leaves nothing of that behind.
  go.OpenPortal.mockResolvedValue(undefined);
  await user.click(dialog.getByRole("button", { name: "Open in the Azure portal" }));
  await waitFor(() => expect(dialog.queryByRole("alert")).toBeNull());
});

// Go can wait minutes for Azure's list of vaults before it knows where the vault is in the portal, and a press is not held back.
test("the dialog's button for the portal is marked while a call of its own is on its way, until the last of them has ended", async () => {
  const { user, dialog } = await look();
  const portal = () => dialog.getByRole("button", { name: "Open in the Azure portal" });
  const marked = () => portal().getAttribute("aria-busy") === "true";
  const answers: [() => void, (e: Error) => void][] = [];
  go.OpenPortal.mockImplementation(() => new Promise<void>((yes, no) => answers.push([yes, no])));
  expect(marked()).toBe(false);
  await user.click(portal());
  await user.click(portal());
  expect(marked()).toBe(true);
  await act(async () => answers[0][0]());
  expect(marked()).toBe(true); // the other one is still on its way
  await act(async () => answers[1][1](trouble(Reason.Other, { message: "Azure's list of your vaults did not come" })));
  expect(marked()).toBe(false);
  expect(dialog.getByText("Azure's list of your vaults did not come")).toBeTruthy();
});

// Azure only says how a vault is set up to those for whom it lists it.
test("a vault that Azure does not list has no such button", async () => {
  go.Settings.mockResolvedValue({ ...(await go.Settings()), pins: ["build-agents"] });
  go.Vaults.mockResolvedValue([vault("web-prod", "Production")]);
  const user = start();
  await user.click(await screen.findByRole("button", { name: "build-agents" }));
  await screen.findByText(/^Opened by name/);
  expect(screen.queryByRole("button", { name: /is protected$/ })).toBeNull();
  expect(go.Protection).not.toHaveBeenCalled();
});

test("the button is not there before Azure has said which vaults it lists", async () => {
  let answer!: (vaults: ReturnType<typeof vault>[]) => void;
  go.Settings.mockResolvedValue({ ...(await go.Settings()), pins: ["payments-prod"] });
  go.Vaults.mockReturnValue(new Promise<ReturnType<typeof vault>[]>((resolve) => (answer = resolve)) as never);
  const user = start();
  await user.click(await screen.findByRole("button", { name: "payments-prod" }));
  await screen.findByRole("button", { name: "Refresh" });
  expect(screen.queryByRole("button", { name: /is protected$/ })).toBeNull();
  await act(async () => answer([vault("payments-prod", "Production")]));
  expect(await screen.findByRole("button", { name: "How payments-prod is protected" })).toBeTruthy();
});
