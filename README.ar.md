[![en](https://img.shields.io/badge/lang-en-green.svg)](https://github.com/OpenNHP/opennhp/blob/main/README.md)
[![zh-cn](https://img.shields.io/badge/lang-zh--cn-green.svg)](https://github.com/OpenNHP/opennhp/blob/main/README.zh-cn.md)
[![zh-tw](https://img.shields.io/badge/lang-zh--tw-green.svg)](https://github.com/OpenNHP/opennhp/blob/main/README.zh-tw.md)
[![de](https://img.shields.io/badge/lang-de-green.svg)](https://github.com/OpenNHP/opennhp/blob/main/README.de.md)
[![ja](https://img.shields.io/badge/lang-ja-green.svg)](https://github.com/OpenNHP/opennhp/blob/main/README.ja.md)
[![fr](https://img.shields.io/badge/lang-fr-green.svg)](https://github.com/OpenNHP/opennhp/blob/main/README.fr.md)
[![es](https://img.shields.io/badge/lang-es-green.svg)](https://github.com/OpenNHP/opennhp/blob/main/README.es.md)
[![id](https://img.shields.io/badge/lang-id-green.svg)](https://github.com/OpenNHP/opennhp/blob/main/README.id.md)
[![ar](https://img.shields.io/badge/lang-ar-green.svg)](https://github.com/OpenNHP/opennhp/blob/main/README.ar.md)

![شعار OpenNHP](docs/images/logo11.png)

# اجعل الإنترنت غير مرئي للمهاجمين

[![Build](https://github.com/OpenNHP/opennhp/actions/workflows/ubuntu-build.yml/badge.svg)](https://github.com/OpenNHP/opennhp/actions/workflows/ubuntu-build.yml)
[![Release](https://img.shields.io/github/v/tag/OpenNHP/opennhp?label=release)](https://github.com/OpenNHP/opennhp/tags)
![License](https://img.shields.io/badge/license-Apache%202.0-green)
[![codecov](https://codecov.io/gh/OpenNHP/opennhp/branch/main/graph/badge.svg)](https://codecov.io/gh/OpenNHP/opennhp)
[![Ask DeepWiki](https://img.shields.io/badge/Ask-DeepWiki-blue)](https://deepwiki.com/OpenNHP/opennhp)

يُخفي OpenNHP خوادمك ومنافذك ونطاقاتك عن الإنترنت العام. لا يردّ أي شيء حتى يُثبت العميل هويته بحزمة مشفّرة واحدة، فلا تجد أدوات المسح والروبوتات والمهاجمون المدعومون بالذكاء الاصطناعي شيئًا يهاجمونه.

يُعدّ **OpenNHP** مجموعة أدوات مفتوحة المصدر وخفيفة، قائمة على التشفير، تطبّق أمن انعدام الثقة (Zero Trust) على البنية التحتية والتطبيقات والبيانات. وهو التطبيق المرجعي لـ *[مواصفة بروتوكول إخفاء البنية التحتية للشبكة (NHP)](https://cloudsecurityalliance.org/artifacts/stealth-mode-sdp-for-zero-trust-network-infrastructure)* الصادرة عن [**تحالف أمن السحابة (CSA)**](https://cloudsecurityalliance.org/)، ويضم بروتوكولين أساسيين:

- **بروتوكول إخفاء البنية التحتية للشبكة (NHP):** يُخفي منافذ الخوادم وعناوين IP وأسماء النطاقات لحماية التطبيقات والبنية التحتية من الوصول غير المصرّح به.
- **بروتوكول إخفاء محتوى البيانات (DHP):** يضمن أمن البيانات وخصوصيتها عبر التشفير والحوسبة السرية (confidential computing)، فتصبح البيانات *"قابلة للاستخدام لكنها غير مرئية".*

**[الموقع](https://opennhp.org) · [الرؤية](https://opennhp.org/vision/) · [عرض حي](https://opennhp.org/demo/) · [التوثيق](https://docs.opennhp.org) · [Discord](https://discord.gg/CpyVmspx5x)**

---

## لماذا OpenNHP

الإنترنت الحديث [غابة مظلمة](https://en.wikipedia.org/wiki/Dark_forest_hypothesis). يتعامل المهاجمون مع كل خدمة يمكن الوصول إليها على أنها هدف، وهم مدعومون أكثر فأكثر بنماذج لغوية كبيرة (LLM) تمسح الخدمات وتتعرّف على بصماتها وتستغلّها بسرعة الآلة عبر [الاستغلال الذاتي للثغرات](https://arxiv.org/abs/2404.08144) (Autonomous Vulnerability Exploitation). و[تتوقع Gartner](https://www.gartner.com/en/newsroom/press-releases/2024-08-28-gartner-forecasts-global-information-security-spending-to-grow-15-percent-in-2025) أن تتزايد الهجمات السيبرانية المدفوعة بالذكاء الاصطناعي بسرعة. أما الدفاعات التقليدية فتتحقق من هوية المستخدمين *بعد* أن تسمح لهم الشبكة بالدخول، فتبقى المنافذ وعناوين IP والنطاقات المكشوفة سطح هجوم دائمًا.

> **في عصر الذكاء الاصطناعي: الظهور = الثغرة.**

يقلب OpenNHP هذا النموذج: **غير مرئي حتى تثبت الثقة.** كل منفذ وعنوان IP واسم مضيف يقف خلف بوابة ترفض كل شيء افتراضيًا (default-deny). لا يُمنح الوصول إلا بعد التحقق من طرقة (knock) موقّعة تشفيريًا والتصريح بها عبر قناة منفصلة (out-of-band). ولا يستطيع المهاجمون استغلال ما لا يستطيعون اكتشافه.

### الجيل الثالث من بروتوكولات إخفاء الشبكة

بروتوكول NHP هو الخطوة التالية في سلسلة من التصاميم القائمة على مبدأ "أخفِ الخدمة أولًا":

| الجيل | البروتوكول | القيود |
|---|---|---|
| 1 | طرق المنافذ (Port Knocking) | نص صريح، عرضة لهجمات إعادة الإرسال |
| 2 | تصريح الحزمة الواحدة (Single Packet Authorization, SPA) | أسرار مشتركة، اتجاه واحد، يُخفي المنافذ فقط في الغالب، مكتوب غالبًا بلغة C/C++ |
| **3** | **NHP** | تشفير حديث، ثنائي الاتجاه ويُعيد حالة الطلب، يُخفي النطاق وعنوان IP والمنافذ، لا يحتفظ بالحالة (stateless) وقابل للتوسع أفقيًا، مكتوب بلغة Go الآمنة من حيث الذاكرة (memory-safe) |

يعمل NHP إلى جانب أنظمة IAM وDNS وFIDO ومحركات سياسات انعدام الثقة الموجودة لديك بدلًا من أن يحل محلها، فهو يوسّع منظومتك التقنية بدلًا من أن يفرض عليك منظومة بديلة.

---

## البنية

يتبع OpenNHP تصميمًا قائمًا على وحدات (modular) من ثلاثة مكونات أساسية، مستوحى من [بنية انعدام الثقة لدى NIST](https://www.nist.gov/publications/zero-trust-architecture):

![بنية OpenNHP](docs/images/OpenNHP_Arch.gif)

| المكون الأساسي | الدور |
|-----------|------|
| **NHP-Agent** | عميل يرسل طلبات طرق مشفّرة للحصول على الوصول |
| **NHP-Server** | يتحقق من الطلبات ويصرّح بها؛ يعمل بشكل مستقل ومنفصل معماريًا عن المضيف المحمي |
| **NHP-AC** | متحكم الوصول الذي يدير قواعد جدار الحماية على الخادم المحمي |

| المكون الإضافي | الدور |
|-----------|------|
| **NHP-Relay** | جسر من HTTP إلى UDP يتيح للوكلاء (agents) العاملين في المتصفح إرسال طرقات NHP عبر HTTPS |
| **NHP-KGC** | مركز توليد المفاتيح للتشفير القائم على الهوية (IBC) |

### تسلسل البروتوكول

**التسجيل (مرة واحدة لكل جهاز).** يُنشئ الوكيل (Agent) زوج مفاتيحه بنفسه، ثم يسجّل المفتاح العام:

1. يطلب الوكيل كلمة مرور لمرة واحدة (`NHP_OTP`)، فتوصلها إضافة المصادقة في الخادم إلى المستخدم (عبر البريد الإلكتروني مثلًا).
2. يرسل الوكيل كلمة المرور ومفتاحه العام (`NHP_REG`)، فيربط الخادم المفتاح بالمستخدم ويرد (`NHP_RAK`).

لا يغادر المفتاح الخاص الجهاز أبدًا.

**الطرق (عند كل وصول).**

1. يرسل الوكيل طرقة مشفّرة (`NHP_KNK`) إلى الخادم.
2. يتحقق الخادم من الطرقة ويرسل طلب تنفيذ (`NHP_AOP`) إلى متحكم الوصول (AC).
3. يفتح متحكم الوصول جدار الحماية ويرد على الخادم (`NHP_ART`).
4. يعيد الخادم إلى الوكيل إقرارًا (`NHP_ACK`) يتضمن معلومات الوصول.
5. يصل الوكيل إلى المورد المحمي عبر متحكم الوصول.

أما الوكلاء العاملون في المتصفح، وهم لا يستطيعون إرسال حزم UDP خام، فيصلون إلى الخادم عبر **NHP-Relay** فوق HTTPS؛ ويمرّر NHP-Relay كل حزمة داخل غلاف `NHP_RLY` مُصادَق عليه.

### التشفير

يأتي OpenNHP بمجموعتي تشفير قابلتين للتبديل:

- **`CIPHER_SCHEME_CURVE`** — Curve25519 + AES-256-GCM + BLAKE2s
- **`CIPHER_SCHEME_GMSM`** — SM2 + SM4-GCM + SM3

وتعتمد كلتاهما على [Noise Protocol Framework](https://noiseprotocol.org/). ويتوفر نمط التشفير القائم على الهوية (IBC) عبر مركز توليد المفاتيح (KGC).

> لتفاصيل البروتوكول ونماذج النشر والتصميم التشفيري، راجع [التوثيق](https://docs.opennhp.org).

---

## بنية المستودع

```
opennhp/
├── nhp/                # مكتبة البروتوكول الأساسية (وحدة Go)
│   ├── core/           # معالجة الحزم، التشفير، بروتوكول Noise، إدارة الأجهزة
│   ├── common/         # الأنواع المشتركة وتعريفات الرسائل
│   ├── keystore/       # تخزين المفاتيح الخاصة مختومة (مشفّرة أثناء التخزين)
│   ├── ebpf/           # برامج eBPF/XDP (تطبيق قواعد AC، مرشِّح الحزم الواردة إلى الخادم)
│   ├── plugins/        # واجهات معالجات الإضافات
│   ├── utils/  log/  metrics/  audit/  etcd/
│   └── ...
├── endpoints/          # الخدمات الخلفية وحزم SDK (وحدة Go، تعتمد على nhp)
│   ├── agent/          # خدمة NHP-Agent، ومعها حزمة SDK لنظامي iOS/Android (agent/iossdk)
│   ├── js-agent/       # حزمة SDK للوكيل بلغة JavaScript للمتصفحات (عبر NHP-Relay)
│   ├── server/         # خدمة NHP-Server
│   ├── ac/             # خدمة NHP-AC (متحكم الوصول)
│   ├── relay/          # خدمة NHP-Relay (جسر من HTTPS إلى UDP)
│   ├── db/             # NHP-DB (وسيط البيانات لبروتوكول DHP)
│   ├── kgc/            # NHP-KGC (مركز توليد المفاتيح)
│   └── keystorecli/    # أمران فرعيان `seal` / `unseal` للمفاتيح، تشترك فيهما كل الخدمات
├── examples/           # إضافات مصادقة للخادم وأمثلة لحزم SDK العميل
├── demoapp/            # تطبيق ويب تجريبي بتسجيل دخول يحميه NHP
├── docker/             # بيئة Docker Compose للمنظومة كاملة
└── docs/               # موقع التوثيق (docs.opennhp.org)
```

---

## البدء السريع

### المتطلبات

- Go 1.26+
- `make`
- Docker وDocker Compose (للعرض التجريبي للمنظومة كاملة)

### البناء

```bash
# بناء كل المكونات
make

# بناء كل خدمة على حدة
make agentd    # NHP-Agent
make serverd   # NHP-Server
make acd       # NHP-AC
make db        # NHP-DB
make relayd    # NHP-Relay
make kgc       # NHP-KGC

```

### الاختبار

```bash
cd nhp && go test ./...
cd endpoints && go test ./...
```

### التشغيل باستخدام Docker

```bash
cd docker && docker-compose up --build
```

اتبع [درس البدء السريع](https://docs.opennhp.org/nhp_quick_start/) لمحاكاة مسار المصادقة كاملًا في بيئة Docker.

### تسجيل وكيل

سجّل مفتاح جهاز لدى خادم عبر مسار كلمة المرور لمرة واحدة (OTP). يطلب منك الأمر أي قيمة لم تمرّرها:

```bash
./nhp-agentd register --email you@example.com --asp-id <auth-service-id> --res-id <resource-id>
```

يُنشئ الوكيل زوج مفاتيحه محليًا، ويطلب من الخادم إرسال كلمة مرور لمرة واحدة، ثم يسجّل المفتاح العام بعد أن تُدخل الرمز. استخدم `nhp-agentd seal` لإبقاء المفتاح الخاص مشفّرًا أثناء التخزين.

---

## العملاء وحزم SDK والعروض الحية

| العميل | أين تجده |
|---|---|
| خدمة الوكيل الأصلية | `nhp-agentd` من `make agentd` |
| حزمة SDK لنظامي iOS / Android | `make iosagentsdk` / `make androidagentsdk` |
| حزمة SDK بلغة JavaScript (للمتصفح) | [`endpoints/js-agent`](endpoints/js-agent)، ترسل الطرقات عبر NHP-Relay |

جرّبه في المتصفح:

- اطرق خادمًا مخفيًا باستخدام حزمة SDK بلغة JavaScript: **[agent.opennhp.org](https://agent.opennhp.org)**
- جرّب تسجيل جهاز خطوة بخطوة (NHP-OTP → NHP-REG): **[reg.opennhp.org](https://reg.opennhp.org)**
- تطبيق ويب يحمي OpenNHP صفحة تسجيل الدخول فيه: **[demo.opennhp.org](https://demo.opennhp.org)**

---

## المساهمة

نرحّب بالمساهمات! يُرجى قراءة [CONTRIBUTING.md](CONTRIBUTING.md) قبل إرسال طلبات الدمج (pull requests).

**ملاحظة:** يجب توقيع كل الإيداعات (commits) بمفتاح GPG أو SSH موثَّق.

```bash
git commit -S -m "your message"
```

---

## الأمان

وجدت ثغرة أمنية؟ يُرجى اتباع إجراءات الإفصاح المسؤول في [SECURITY.md](SECURITY.md) بدلًا من فتح بلاغ (issue) عام.

---

## الرعاة

<a href="https://layerv.ai">
  <img src="docs/images/layerv_logo.png" height="40" alt="شعار LayerV.ai">
</a>
&nbsp;&nbsp;
<a href="https://www.atlascloud.ai/">
  <img src="docs/images/atlascloud_logo.png" height="40" alt="شعار Atlas Cloud">
</a>
&nbsp;&nbsp;
<a href="https://cloud.tencent.com/">
  <img src="docs/images/tencentcloud_logo.svg" height="40" alt="شعار Tencent Cloud">
</a>

---

## الترخيص

صادر بموجب [رخصة Apache 2.0](LICENSE).

## التواصل

- البريد الإلكتروني: [support@opennhp.org](mailto:support@opennhp.org)
- Discord: [انضم إلى خادم Discord الخاص بنا](https://discord.gg/CpyVmspx5x)
- الموقع: [https://opennhp.org](https://opennhp.org)
