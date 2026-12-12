Bug: Sign Out in UAT leaves the user signed in

UAT is served over HTTPS, so the test-auth login stores the session in the `__Secure-` prefixed session
cookie (`auth.SecureCookieName`). Sign Out redirects to `/` but the user is still signed in. The sign-out
response captured live from UAT was:

    set-cookie: __Secure-authjs.session-token=; Path=/; Max-Age=0

Make the test-auth controller's sign-out (`POST /auth/signout`) actually sign the user out over HTTPS:
it must still redirect (302) and expire both session cookies (`auth.PlainCookieName` and
`auth.SecureCookieName`) in a way browsers accept, with the same `HttpOnly` and `SameSite=Lax` attributes
the login sets. Add a test.
