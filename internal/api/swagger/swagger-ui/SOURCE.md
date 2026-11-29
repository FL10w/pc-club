# Vendored Swagger UI

Pinned version: **5.34.1**. Runtime downloads and CDN access are not required.

Official upstream release:
https://github.com/swagger-api/swagger-ui/releases/tag/v5.34.1

Unmodified distribution files were downloaded from:

- https://raw.githubusercontent.com/swagger-api/swagger-ui/v5.34.1/dist/swagger-ui-bundle.js
- https://raw.githubusercontent.com/swagger-api/swagger-ui/v5.34.1/dist/swagger-ui.css
- https://raw.githubusercontent.com/swagger-api/swagger-ui/v5.34.1/dist/swagger-ui-bundle.js.LICENSE.txt
- https://raw.githubusercontent.com/swagger-api/swagger-ui/v5.34.1/LICENSE

Licensing: Apache-2.0 for Swagger UI; bundled third-party notices are retained in
`swagger-ui-bundle.js.LICENSE.txt`. These files are embedded into the Go binary.
The optional development source map is not included.

SHA-256:

```text
swagger-ui-bundle.js              36EEB4D5640B9C036B1D0F854499AF1CCEEBBDB260B790A03A18BE5E8488FBF5
swagger-ui.css                    C3CFE8248C4B0B89673600FB829924EAFBAC6DE4BC4B2B06F5F5243483074D0A
swagger-ui-bundle.js.LICENSE.txt   37EB6E7E59AED57B2C1ACF076574B818EA07B74265717E0BD67B59E0BAF9ABBB
LICENSE                           CFC7749B96F63BD31C3C42B5C471BF756814053E847C10F3EB003417BC523D30
```

`../openapi.json` is the maintained API contract. It describes the existing B
handlers, not SQL-only routines or endpoints owned by developer A. No code
generation or Go dependency is required to serve the contract and UI.
