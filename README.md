# Custom vcpkg distribution

This repository produces self-contained vcpkg filesystem-registry bundles with:

- an exact, pinned release of [`microsoft/vcpkg`](https://github.com/microsoft/vcpkg);
- replacement ports and upstream-port patches from [`ports/`](ports);
- a configurable authenticated download proxy;
- Linux, macOS, and Windows release archives.

It intentionally contains no upstream vcpkg history. The supported upstream tag is recorded in [`vcpkg-upstream-tag.txt`](vcpkg-upstream-tag.txt).

## Customized ports

Directories containing only `.patch` files modify the corresponding port from the
pinned upstream registry. Directories containing a `vcpkg.json` and
`portfile.cmake` replace or add a complete port.

Functional and source customizations:

- `argparse`: adds `get_program_name()`.
- `boost-build`: installs the bundled Boost license without a separate download.
- `boost-cmake`: installs the bundled Boost license without a separate download.
- `https-client`: packages `alex-gv/https_client`.
- `libpq`: downloads PostgreSQL from its GitHub source archive.
- `minio-cpp`: backports the no-active-sockets fix onto upstream commit `bc08d87`.
- `mip-protection-sdk`: packages platform SDK archives.
- `openssl`: permits dynamic linkage only.

Proxy-routing customizations promote a fallback URL covered by [`routes.txt`](routes.txt)
to the first position in the upstream port's download list. They currently cover
`cgicc`, `gdbm`, `gettext`, `gettext-libintl`, `glpk`, `gmp`, `gperf`, `gsasl`,
`gsl`, `guile`, `libiconv`, `libidn2`, `libltdl`, `libmicrohttpd`, `libosip2`,
`libressl`, `libtasn1`, `libunistring`, `mpc`, `mpfr`, `ncurses`, `octave`,
`readline-unix`, and `vcpkg-make`.

The repository skills under [`.agents/skills/`](.agents/skills) can audit the
pinned upstream registry for routed fallback URLs, write the findings to
`packages.txt`, and generate one minimal patch per affected port. Regenerate the
audit whenever the pinned upstream tag or `routes.txt` changes; treat
`packages.txt` as the input list for patch generation, not as a registry.

## Local port test

Bootstrap the pinned upstream checkout, then let overlay ports replace or extend its registry:

```sh
tests/test-ports-linux.sh /path/to/vcpkg
```

See [`CONTRIBUTING.md`](CONTRIBUTING.md) or invoke the repository's `vcpkg-local-development` skill for the complete workflow.

GitHub Actions delegates validation to the executable scripts under [`tests/`](tests), so the same checks can be run locally.

Test every port with a functional or source patch. The proxy-routing patches all
make the same mechanical URL-order change, so testing `vcpkg-make` through the
proxy is sufficient to represent that group.

To start only the local test proxy:

```sh
container_id="$(tests/start-proxy.sh routes.txt https://127.0.0.1:8443 build/nginx)"
# Stop the proxy when finished:
docker rm -f "$container_id"
```

The script takes a routes file, an HTTPS URL with a local IP address or `localhost` and optional port (default: 8443), and a directory for nginx configuration, TLS files, and `.htpasswd`. It uses test credentials `user` / `secret` and a self-signed certificate. On success it prints the container ID; on startup failure it removes the container. Generated files remain in the supplied directory.

## Proxy configuration

The downloader is configured as a vcpkg `x-script` asset source. Pass the proxy configuration and route file to the script as CMake arguments:

```sh
export X_VCPKG_ASSET_SOURCES="clear;x-script,cmake -DURL={url} -DSHA512={sha512} -DDST_FILE={dst} -DPROXY_URL=https://proxy.example.com -DPROXY_USERNAME=user -DPROXY_PASSWORD=secret -DTLS_VERIFY=ON -DPROXY_ROUTES=$VCPKG_ROOT/scripts/routes.txt -P $VCPKG_ROOT/scripts/download.cmake;x-block-origin"
```

`PROXY_URL` is the proxy base URL. `PROXY_ROUTES` accepts the path to a route file; each non-empty line contains an HTTPS origin and its proxy path separated by one space. The distribution's routes are defined in [`routes.txt`](routes.txt).

## Releases

The release workflow builds one archive per supported runner. Its optional `tag` input names the bundle release; it never selects the upstream vcpkg version. Without an input, the bundle tag defaults to the value in [`vcpkg-upstream-tag.txt`](vcpkg-upstream-tag.txt), producing archive names such as `vcpkg-2026.07.29-linux.zip`. The upstream version itself always comes from that file. Releases are intentionally mutable: rerunning a release with the same bundle tag replaces all archives and moves that tag to the customization commit used for the rebuild.

The upstream monitor runs on the first day of every month at 06:23 UTC and can also be started manually. When `microsoft/vcpkg` publishes a newer stable GitHub release, the bot opens or updates a pull request changing `vcpkg-upstream-tag.txt` and dispatches the test workflow for the bot branch. Merging that pull request automatically runs the release workflow and publishes the Linux, macOS, and Windows custom bundles. Manual release runs remain available for rebuilding an existing custom release.
