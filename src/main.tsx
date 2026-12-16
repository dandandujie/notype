import React from "react";
import ReactDOM from "react-dom/client";
import { App } from "./App";
import { OverlayView } from "./OverlayView";
import "./styles.css";

const isOverlay = window.location.hash.startsWith("#/overlay");
if (isOverlay) {
  document.documentElement.classList.add("overlay-mode");
  document.body.classList.add("overlay-mode");
}

ReactDOM.createRoot(document.getElementById("root")!).render(
  <React.StrictMode>{isOverlay ? <OverlayView /> : <App />}</React.StrictMode>,
);
