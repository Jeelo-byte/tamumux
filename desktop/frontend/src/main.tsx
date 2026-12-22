import React from "react";
import ReactDOM from "react-dom/client";
import App from "./App";
import { isWails, setBridge } from "./lib/bridge";
import { createMockBridge } from "./lib/mockBridge";
import "./styles.css";

if (!isWails()) {
  setBridge(createMockBridge());
}

ReactDOM.createRoot(document.getElementById("root") as HTMLElement).render(
  <React.StrictMode>
    <App demo={!isWails()} />
  </React.StrictMode>,
);
