import React from "react";
import ReactDOM from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import App from "./App";
import { getAppBasePath } from "./lib/appBase";
import "./globals.css";

ReactDOM.createRoot(document.getElementById("root")!).render(
  <React.StrictMode>
    <BrowserRouter basename={getAppBasePath() || undefined}>
      <App />
    </BrowserRouter>
  </React.StrictMode>
);
