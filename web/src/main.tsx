import { render } from "solid-js/web";
import { App } from "./App";
import { createRouter } from "./router";
import { wsURL, WsClient } from "./ws/client";
import "./styles.css";

const router = createRouter(window.history, window.location.pathname);
window.addEventListener("popstate", () => router.sync(window.location.pathname));

const ws = new WsClient(wsURL(window.location));
window.addEventListener("online", () => ws.retryNow());

render(() => <App router={router} ws={ws} />, document.getElementById("root")!);
