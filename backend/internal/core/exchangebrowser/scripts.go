package exchangebrowser

type pageSession struct {
	DeviceID string `json:"deviceId"`
	JWTToken string `json:"jwtToken"`
}

const appReadyJS = `(() => {
  const app = document.querySelector("#app");
  return document.readyState !== "loading" && !!app &&
    app.getClientRects().length > 0 && getComputedStyle(app).visibility !== "hidden";
})()`

// Only the official SDK is called. sessionStorage is read *only* when the
// 15-second SDK timer expires. The cookie is read from this document, not a
// browser-wide cookie jar. Keeping both reads in one promise makes a document
// refresh discard the entire tuple. Nothing is written to storage or logged.
const readSessionJS = `(() => new Promise((resolve) => {
  let finished = false;
  let deviceDone = false;
  let sdkCalled = false;
  let deviceId = "";
  let sdkTimer;
  let sdkPoll;
  let jwtTimer;
  const finish = (jwtToken) => {
    if (finished) return;
    finished = true;
    clearTimeout(sdkTimer);
    clearInterval(sdkPoll);
    clearTimeout(jwtTimer);
    resolve({deviceId, jwtToken});
  };
  const readJWT = (started) => {
    if (finished) return;
    let jwt = "";
    try {
      jwt = (document.cookie.match(/(?:^|;\s*)jwtToken=([^;]+)/) || [])[1] || "";
    } catch (_) {}
    if (jwt || Date.now() - started >= 15000) return finish(jwt);
    jwtTimer = setTimeout(() => readJWT(started), 300);
  };
  const finishDevice = (value) => {
    if (deviceDone || finished) return;
    deviceDone = true;
    clearTimeout(sdkTimer);
    clearInterval(sdkPoll);
    deviceId = typeof value === "string" ? value : "";
    readJWT(Date.now());
  };
  const callSDK = () => {
    if (sdkCalled || deviceDone || !window.SMSdk) return;
    sdkCalled = true;
    try {
      window.SMSdk.ready(() => {
        try {
          finishDevice(window.SMSdk.getDeviceId ? window.SMSdk.getDeviceId() : "");
        } catch (_) { finishDevice(""); }
      });
    } catch (_) { finishDevice(""); }
  };
  sdkTimer = setTimeout(() => {
    let stored = "";
    try { stored = sessionStorage.getItem("deviceId") || ""; } catch (_) {}
    finishDevice(stored);
  }, 15000);
  sdkPoll = setInterval(callSDK, 300);
  callSDK();
}))()`
