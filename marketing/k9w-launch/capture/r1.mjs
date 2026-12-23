import {chromium,page,cmd,sleep,rec} from "./lib.mjs";
const b=await chromium.launch(),want=process.argv.slice(2);
const J={
 async tm(){const p=await page(b);await cmd(p,"traffic",1800);await p.keyboard.press("v");await sleep(1200);await p.mouse.move(5,300);await rec(p,"tm",async m=>{await sleep(1300);const c=p.locator('.tm-node[aria-label*="payments-sync"]').first(),q=await c.boundingBox();await p.mouse.move(q.x+60,q.y+25,{steps:12});await sleep(300);m("click");await c.click();await sleep(1500)})},
 async xray(){const p=await page(b);await cmd(p,"deploy shop",1500);await rec(p,"xray",async m=>{await p.keyboard.type("/payments",{delay:40});await p.keyboard.press("Enter");await sleep(500);m("x");await p.keyboard.press("Shift+X");await sleep(1800)});0},
 async rs(){const p=await page(b);await cmd(p,"rightsizing shop",1800);await rec(p,"rs",async m=>{await sleep(500);await p.keyboard.type("/worker",{delay:60});await p.keyboard.press("Enter");await sleep(900);m("apply");await p.keyboard.press("u");await sleep(1800)});0},
 async logs(){const p=await page(b);await cmd(p,"deploy shop",1500);await rec(p,"logs",async m=>{await sleep(300);m("l");await p.keyboard.press("l");await sleep(2600)});0},
 async hist(){const p=await page(b);await cmd(p,"deploy shop",1500);await rec(p,"hist",async m=>{await sleep(300);m("h");await p.keyboard.press("Shift+H");await sleep(2000)});0},
 async helm(){const p=await page(b);await cmd(p,"helm shop",1500);await rec(p,"helm",async m=>{await sleep(300);await p.keyboard.press("r");await sleep(900);await p.keyboard.press("j");await sleep(250);await p.keyboard.press("j");await sleep(250);m("roll");await p.keyboard.press("r");await sleep(1300)});0},
 async ov(){const p=await page(b);await rec(p,"ov",async()=>{await sleep(1800)})},
};
await Promise.all(want.map(async k=>{try{await J[k]()}catch(e){console.log("FAIL",k,e.message.slice(0,200))}}));await b.close();
