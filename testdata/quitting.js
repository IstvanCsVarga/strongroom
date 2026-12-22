// Copies secrets to other vaults in the app's own page. While they are on their
// way, the test quits the app and closes its window, and answers the questions
// of the system: twice with no, and then with yes.
import { click, find, report, run, wait } from "/person.js";

// copy sends the secrets of the vault to another one, and waits until the
// first of them is on its way.
const copy = async (to) => {
  await click("button[aria-disabled=false]", "Copy secrets to another vault");
  const vault = await find("dialog select");
  vault.value = to;
  vault.dispatchEvent(new Event("change", { bubbles: true }));
  await wait(100);
  await click("dialog button", "Copy");
  await report("press Copy");
  await find("dialog .outcome p.hint");
};

// copied waits for the end, and returns what the page says about it.
const copied = async () => {
  await find("dialog button", "Done");
  const said = (await find("dialog [role=status] p")).textContent;
  await click("dialog button", "Done");
  return said;
};

run(async () => {
  await click("nav button", "payments-prod");
  await find("[role=gridcell].name", "smtp-password");

  await copy("sandbox");
  await report("quit");
  await report("press Cancel");
  await report(`after quitting: ${await copied()}`);

  await copy("web-dev");
  await report("close");
  await report("press Cancel at once");
  await report(`after closing: ${await copied()}`);

  // After a yes the app is gone, and this page with it. It only gets further
  // if the app has stayed.
  await copy("web-stg");
  await report("quit");
  await report("press Quit");
  await report(`after a yes: ${await copied()}`);
});
