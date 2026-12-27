// Looks around in the app's own page, copies a secret, and notes what Go sends.
import { click, find, report, run, wait } from "/person.js";

const sent = [];
const load = window.fetch;
window.fetch = async (...args) => {
  const answer = await load(...args);
  sent.push(await answer.clone().text());
  return answer;
};

// key presses a real key. What becomes of it is also up to the system and to
// the web view, which have their own ideas about Tab and some shortcuts.
const key = async (name) => {
  await report(`key ${name}`);
  await wait(100);
};

// look chooses a theme and waits until the page has it. Then the web view knows
// how the system's own parts look.
const look = async (theme) => {
  await click("label", theme);
  const page = document.documentElement.dataset;
  const system = matchMedia("(prefers-color-scheme: dark)");
  const done = () => page.theme === theme.toLowerCase() && system.matches === (theme === "Dark");
  for (const end = Date.now() + 10_000; !done() && Date.now() < end; ) await wait(50);
  return `${page.theme}, dark system: ${system.matches}`;
};

run(async () => {
  await click("nav button", "payments-prod");
  const row = await find("[role=gridcell].name", "smtp-password");
  await report(`row: ${row.parentElement.getBoundingClientRect().height}`);
  row.click();
  await click("button", "Show value");
  const value = (await find("pre")).textContent;
  await report(`shown: ${value.slice(0, 5)}`);
  // Whoever selects everything selects the value, too. Only Go may copy it. A
  // mouse selects more and more, not everything at once.
  getSelection().selectAllChildren(await find("h2"));
  await wait(200);
  getSelection().selectAllChildren(document.body);
  const copy = new ClipboardEvent("copy", { bubbles: true, cancelable: true });
  getSelection().anchorNode.dispatchEvent(copy);
  await report(`selected: ${getSelection().toString().includes(value)}`);
  await report(`the browser copies it: ${!copy.defaultPrevented}`);
  await wait(1000); // for the test to look at what Linux makes of a selection
  await report(`still selected: ${getSelection().toString().includes(value)}`);
  await report("offers");
  await click("button", "Hide value");
  await wait(100);
  await report(`hidden: ${!document.documentElement.outerHTML.includes(value)}`);
  await click("button", "Copy value");
  await find("button", "Clear now");
  await report(`answers with the value: ${sent.filter((s) => s.includes(value)).length}`);
  await report(`answers with a token: ${sent.filter((s) => s.includes("eyJ")).length}`);
  await report(`fits: ${document.documentElement.scrollWidth <= innerWidth && document.documentElement.scrollHeight <= innerHeight}`);

  // Until the page knows its theme, the window's colour has to show.
  const root = document.documentElement;
  delete root.dataset.theme;
  const first = `${getComputedStyle(root).colorScheme} ${getComputedStyle(document.body).backgroundColor}`;
  root.dataset.theme = "light";
  await report(`without a theme: ${first}`);

  await click("button", "Settings");
  await report(`dark: ${await look("Dark")}`);
  await report(`light: ${await look("Light")}`);
  await click("button", "Done");

  const field = await find("input", "Find in payments-prod");
  field.focus();
  // A key comes from outside the page, which takes a moment over it. So each
  // one is waited for before the next, or a slow key is taken for a lost one.
  for (const [name, typed] of [["a", "a"], ["b", "ab"], ["BackSpace", "a"]]) {
    await key(name);
    for (const end = Date.now() + 5_000; field.value !== typed && Date.now() < end; ) await wait(50);
  }
  await report(`typed: ${field.value}`);
  await key("BackSpace");
  let stops = 0;
  do await key("Tab");
  while (document.activeElement !== field && ++stops < 100);
  await report(`tab goes round: ${stops > 0 && document.activeElement === field}`);
  await key("mod+w");
  // The key comes from outside the page, which takes a moment over it.
  const tabs = () => document.querySelectorAll("[role=tab]").length;
  for (const end = Date.now() + 5_000; tabs() && Date.now() < end; ) await wait(50);
  await report(`left open: ${tabs()}`);
  await report("inspector");
});
