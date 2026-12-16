import React, { useEffect, useState } from "react";
import { events, type OverlayState } from "./mygo";

export const OverlayView: React.FC = () => {
  const [state, setState] = useState<OverlayState>({
    active: false,
    mode: "background",
    showCursor: false,
  });

  useEffect(() => {
    const off = events.onOverlay((next) => setState(next));
    return () => {
      off();
    };
  }, []);

  if (!state.active) {
    return null;
  }

  return (
    <div className="overlay-root">
      {state.highlights?.map((h, i) => (
        <div
          key={i}
          className={`overlay-box kind-${h.kind}`}
          style={{
            left: `${h.x}px`,
            top: `${h.y}px`,
            width: `${Math.max(h.w, 24)}px`,
            height: `${Math.max(h.h, 24)}px`,
          }}
        >
          {(h.label || h.confidence) && (
            <div className="overlay-tag">
              {h.label && <span>{h.label}</span>}
              {h.confidence ? (
                <span className="overlay-conf">{Math.round(h.confidence * 100)}%</span>
              ) : null}
            </div>
          )}
        </div>
      ))}

      {state.showCursor && (
        <div
          className="overlay-beacon"
          style={{
            left: `${state.cursorX ?? 0}px`,
            top: `${state.cursorY ?? 0}px`,
          }}
        />
      )}

      {state.statusText && (
        <div className="overlay-pill">
          <span className="pill-dot" />
          <span className="pill-tier">{state.tier || state.mode}</span>
          <span className="pill-text">{state.statusText}</span>
          <span className="pill-esc">Esc ×2 急停</span>
        </div>
      )}
    </div>
  );
};
