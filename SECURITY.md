# Security policy

Vapra LAN is a small, local-first file-transfer tool. Please do not publish a working pairing URL, token, certificate, private key, or a packet capture containing one in a public issue or pull request.

## Reporting a vulnerability

- Use GitHub's private vulnerability reporting / Security Advisory form for this repository when it is enabled, or contact the maintainer privately through the account that owns the repository.
- Include the affected version, operating system, reproduction steps, and impact. Do **not** include a live token or private key; replace credentials with a redacted placeholder.
- This project is a pre-release source tree; there is no separate bug bounty or paid support commitment.

## Credentials and local data

- Every `vapralan.exe` startup generates fresh 256-bit random tokens for upload and PC-to-phone send. Token-bearing URLs, QR images, screenshots and terminal output (stdout) are credentials for that live process.
- Tokens must not be written to logs, stderr, acceptance/performance reports or Git. The product reports and tests redact them; test fixtures and documentation use placeholders only.
- Never commit private keys, certificate files (`.pem`, `.p12`, `.mobileprovision`, etc.), signing credentials, release APKs/IPAs, local config or generated self-signed dev-relay certificates. The root `.gitignore` blocks these paths; packaging scripts keep binaries outside Git history.
- GitHub Actions secrets are not present in this repository. Apple signing for an iPhone IPA is **BLOCKED** until the owner configures their own certificate/provisioning secrets; the provided iOS CI workflow builds and tests only an unsigned simulator product (`CODE_SIGNING_ALLOWED=NO`).

## Network boundaries

- LAN HTTP upload (default TCP 18080) is plaintext HTTP for this trusted IPv4 LAN use case. LAN PC → phone send (default TCP 18081) is plaintext TCP. Both restrict connections to RFC1918 LAN sources plus loopback; the send app **actively connects** to the PC and never listens.
- The opt-in `-allow-firewall` rules are private/domain only. On a Windows Public network profile those rules do not apply and a phone cannot upload; the startup diagnostics and firewall error/confirmation messages tell the user to change the trusted Wi-Fi to Private at Windows Settings > Network & internet > Wi-Fi properties. The program never adds a Public-profile rule automatically. If Public-profile rules are supported in the future, they must also restrict `RemoteAddress` to RFC1918 subnets and document the risk: Public usually means an untrusted network, other local devices may reach the plaintext service, an RFC1918 restriction is not authentication, and exposing ports to the internet remains forbidden.
- **Never port-forward or expose these ports on the public Internet**, and do not treat a private IP address as authentication. The upload path token is in the URL; treat it as a password for the live session.
- The optional remote upload mode uses HTTPS/WSS relay plus end-to-end encryption. The relay does not hold the token or file plaintext. Remote PC → phone, P2P/STUN/ICE/WebRTC, accounts, cloud storage and automatic updates are out of scope/BLOCKED.
- iOS only connects to strict RFC1918 IPv4 literals and never performs DNS lookups. The app does not access the internet. It does not listen on a port.

## Release verification

Download only from the repository's GitHub Releases page. Each release includes a `SHA256SUMS.txt` and `RELEASE_NOTES.md`.

On Windows PowerShell:

```powershell
Get-FileHash .\vapralan.exe -Algorithm SHA256
Get-Content .\SHA256SUMS.txt
# Or verify the packaged directory with scripts/verify-release.ps1 from this repository:
.\scripts\verify-release.ps1 -ReleaseDir .\release\<version>
```

On macOS/Linux from an unpacked release directory:

```sh
sha256sum -c SHA256SUMS.txt
```

The expected Windows exe/Android APK are built binaries. The iOS deliverable is a source archive only; **there is no signed IPA**. Source and docs can be inspected without executing any binary. Only download from the project's official release URL if you have one; this local package has no GitHub remote configured yet.

## Supported versions

Security fixes target the current release candidate and `master`. Older local builds are not supported. The repository does not currently include a LICENSE file; selecting a license is an owner decision and is outside the security policy.

## License

No license has been added by this work. Do not assume permission to redistribute beyond the owner's rights; the owner should choose a license before a public GitHub release.
