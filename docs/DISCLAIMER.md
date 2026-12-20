# ⚖️ Legal Disclaimer & Ban Liability Waiver 🛡️

> [!CAUTION]
> **PLEASE READ THIS DOCUMENT BEFORE INSTALLING, COMPILING, OR EXECUTING SPLIXO.**
> 🔗 [Back to Project README.md](../README.md) | [🤝 Contributor Guide](../CONTRIBUTING.md)

---

## 1. 🔬 Academic, Research & Educational Scope

**Splixo** is open-source desktop software for managing downloads, network adapters, and optional local traffic routing:
- 🔌 **Local Virtual Interfaces**: Wintun on Windows and TUN on Linux for the local-router feature.
- 🛣️ **Local Route Management**: Adds and removes routes needed by the opt-in local router.
- ⚡ **Adapter-Bound Connections**: Uses local operating-system interface selection for supported connections and range downloads.
- 📥 **Download and Torrent Management**: Provides pause, resume, and queue features where supported by the relevant protocol.

This codebase is provided as free reference material for network engineers, students, and systems researchers.

---

## 2. 🚫 Zero Game Tampering & Anti-Cheat Ethics

Splixo operates on network traffic and does not modify game state:
- ❌ **No Virtual Memory Access**: Splixo does not invoke `OpenProcess`, `ReadProcessMemory`, or `WriteProcessMemory`.
- ❌ **No Code / DLL Injection**: Splixo does not inject `.dll` files into third-party applications.
- ❌ **No Socket Hooking (WinDivert / LSP / WFP)**: Splixo does not hook an application's internal socket layer.
- ❌ **No Gameplay Exploits**: Splixo does not alter gameplay inputs or provide a gameplay advantage.

---

## 3. 🛑 COMPLETE DISCLAIMER OF LIABILITY REGARDING ACCOUNT BANS ⚠️

> [!WARNING]
> ### 🚨 READ CAREFULLY: NO RESPONSIBILITY FOR ACCOUNT SANCTIONS 🚨
> 
> Game publishers and anti-cheat developers—including **Riot Games, Valve Corporation, Krafton, Electronic Arts (EA), Activision Blizzard, Ubisoft, Tencent, and BattlEye Innovations**—maintain proprietary, closed-source security solutions (such as **Riot Vanguard, Valve Anti-Cheat, BattlEye, Easy Anti-Cheat, RICOCHET, and ACE**).
> 
> 1. **Proprietary Anti-Cheat Autonomy**: Anti-cheat systems use automated behavioral heuristics and telemetry. The developers of Splixo **CANNOT guarantee** that a third-party anti-cheat will not flag network proxies or virtual network adapters.
> 2. **Terms of Service (ToS) Discretion**: Game publishers retain the unilateral legal right to terminate, suspend, or restrict accounts for any reason, including the use of third-party network routing software.
> 3. **EXPRESS WAIVER OF LIABILITY**:  
>    **UNDER NO LEGAL THEORY (WHETHER IN CONTRACT, TORT, NEGLIGENCE, OR OTHERWISE) SHALL THE AUTHORS, REPOSITORY OWNERS, MAINTAINERS, OR CONTRIBUTORS OF SPLIXO BE LIABLE FOR ANY:**
>    - ⛔ **Permanent or Temporary Account Bans / Suspensions**
>    - 💻 **Hardware ID (HWID) Bans or System Blacklisting**
>    - 🎖️ **Loss of Competitive Ranks, Match History, or Leaderboard Standing**
>    - 💸 **Loss of In-Game Currency, Skins, Battle Passes, or Digital Purchases**
>    - 📉 **Damages, System Instability, or Network Downtime**
> 4. **User Assumption of Risk**: By using Splixo, you acknowledge that you have read and understood this notice and that **you choose to use this software entirely at your own individual risk and discretion**.

---

## 4. 📜 License & "AS IS" Warranty Clause

As stipulated in the **[MIT License](../LICENSE)**:

> THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.

---

## 5. 🏷️ Nominative Fair Use & Intellectual Property Notice ⚖️

All game titles, publisher/developer names, trade dress, and associated insignias (including *Valorant*, *Counter-Strike 2*, *PUBG*, *Apex Legends*, *League of Legends*, *The Finals*, *Call of Duty*, *Delta Force*, *Overwatch 2*, *Rainbow Six Siege*, *Dota 2*, and their respective marks belonging to Valve, Riot Games, Electronic Arts, Krafton, Activision, Ubisoft, and TiMi Studio Group) are trademarks or registered trademarks of their respective legal copyright holders.

Splixo is an independent open-source network utility. It is **not** endorsed by, affiliated with, sponsored by, or associated with any game developer or publisher.

---

🔗 **Return to Main Documentation**:
- 🏠 [**Project README**](../README.md)
- 🤝 [**Contributor Guide**](../CONTRIBUTING.md)
- 📐 [**Architecture Overview**](ARCHITECTURE.md)
- 🚀 [**Deployment Guide**](DEPLOYMENT.md)
- 🌐 [**Game Profiles & CIDRs**](PROFILES.md)
