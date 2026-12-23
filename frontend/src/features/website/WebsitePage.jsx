import { useEffect, useState } from 'react'
import { websiteSample } from './websiteContent.js'
import './WebsitePage.css'

// Halaman utama website Salira (rute "/").
// Bahasa Indonesia (bawaan) dan Jepang, tombol ID/日本語 di kanan atas,
// pilihan bahasa disimpan di localStorage "salira:website:lang".
// Tombol "Scan QR di Meja untuk Pesan" menuju bagian Cara Pesan /
// Kunjungi Kami, bukan /order tanpa QR: pelanggan tidak memilih/
// mengubah nomor meja dari website, meja ditentukan QR di meja. Rute staf tidak ditampilkan
// di navigasi utama; hanya tautan kecil "Login Staf" di footer.
//
// Jam buka, alamat, dan telepon sudah data asli; foto, menu, dan harga
// masih CONTOH. Semua tinggal di websiteContent.js supaya mudah diganti.

const LANG_KEY = 'salira:website:lang'

const text = {
  id: {
    tagline: 'Restoran Indonesia di Jepang',
    navStory: 'Cerita Kami',
    navMenu: 'Menu Andalan',
    navOrder: 'Cara Pesan',
    navVisit: 'Kunjungi Kami',
    heroKicker: 'Selamat datang di Salira',
    heroTitle: 'Rasa Indonesia, disajikan dengan hangat di Jepang.',
    heroBody:
      'Masakan rumahan Indonesia dengan rempah pilihan: rendang yang dimasak perlahan, sate bakar, sambal segar, dan nasi hangat di setiap piring.',
    heroOrder: 'Scan QR di Meja untuk Pesan',
    heroMenu: 'Lihat Menu Andalan',
    sampleNote: 'Foto, menu, dan harga di halaman ini masih contoh.',
    storyKicker: 'Cerita Kami',
    storyTitle: 'Dari dapur Indonesia, untuk meja Anda.',
    storyBody1:
      'Salira menghadirkan masakan Indonesia yang akrab dan mengenyangkan: bumbu yang dimasak sampai matang, sambal yang dibuat segar, dan porsi yang jujur.',
    storyBody2:
      'Duduk, pindai QR di meja Anda, dan pesan langsung dari ponsel. Pesanan diteruskan ke dapur dan kasir, Anda tinggal menikmati makanannya.',
    menuKicker: 'Menu Andalan',
    menuTitle: 'Yang paling dicari pelanggan.',
    menuNote: 'Menu dan harga contoh — daftar asli menyusul dari dapur Salira.',
    orderKicker: 'Cara Pesan',
    orderTitle: 'Pesan dari meja, tanpa antre.',
    steps: [
      {
        title: 'Pindai QR di meja',
        body: 'Setiap meja punya QR sendiri. Pindai dengan kamera ponsel, langsung masuk ke meja Anda.',
      },
      {
        title: 'Pilih dan pesan',
        body: 'Lihat menu, pilih hidangan dan catatan Anda, lalu kirim pesanan ke dapur.',
      },
      {
        title: 'Bayar di kasir',
        body: 'Setelah makan, bayar tunai di kasir. Tagihan Anda sudah tercatat rapi.',
      },
    ],
    orderCta: 'Scan QR di Meja untuk Pesan',
    visitKicker: 'Kunjungi Kami',
    visitTitle: 'Jam buka dan alamat.',
    hoursLabel: 'Jam Buka',
    addressLabel: 'Alamat',
    phoneLabel: 'Telepon',
    footerTagline: 'Restoran Indonesia di Jepang',
    staffLogin: 'Login Staf',
    rights: 'Salira. Seluruh hak cipta dilindungi.',
  },
  ja: {
    tagline: '日本にあるインドネシア料理店',
    navStory: '私たちについて',
    navMenu: 'おすすめメニュー',
    navOrder: 'ご注文方法',
    navVisit: 'アクセス',
    heroKicker: 'サリラへようこそ',
    heroTitle: 'インドネシアの味を、日本で温かく。',
    heroBody:
      'じっくり煮込んだレンダン、炭火焼きのサテ、作りたてのサンバル、温かいご飯。家庭的なインドネシア料理をお届けします。',
    heroOrder: 'テーブルのQRを読み取って注文',
    heroMenu: 'おすすめを見る',
    sampleNote: 'このページの写真、メニュー、価格はサンプルです。',
    storyKicker: '私たちについて',
    storyTitle: 'インドネシアの台所から、あなたのテーブルへ。',
    storyBody1:
      'サリラは、しっかり炒めたスパイス、作りたてのサンバル、正直な量で、ほっとするインドネシア料理をお出しします。',
    storyBody2:
      '席に座ってテーブルのQRコードを読み取り、スマートフォンからそのままご注文いただけます。ご注文は厨房とレジに届きます。',
    menuKicker: 'おすすめメニュー',
    menuTitle: '人気の料理。',
    menuNote: 'メニューと価格はサンプルです。実際のメニューは追ってお知らせします。',
    orderKicker: 'ご注文方法',
    orderTitle: '並ばずに、テーブルから注文。',
    steps: [
      {
        title: 'テーブルのQRを読み取る',
        body: 'テーブルごとにQRコードがあります。カメラで読み取ると、そのテーブルの画面が開きます。',
      },
      {
        title: '選んで注文する',
        body: 'メニューを見て料理とご希望を選び、厨房へ注文を送ります。',
      },
      {
        title: 'レジでお支払い',
        body: 'お食事のあと、レジで現金でお支払いください。お会計は記録されています。',
      },
    ],
    orderCta: 'テーブルのQRを読み取って注文',
    visitKicker: 'アクセス',
    visitTitle: '営業時間と住所。',
    hoursLabel: '営業時間',
    addressLabel: '住所',
    phoneLabel: '電話',
    footerTagline: '日本にあるインドネシア料理店',
    staffLogin: 'スタッフログイン',
    rights: 'Salira. All rights reserved.',
  },
}

function formatYen(amount) {
  return `¥${amount.toLocaleString('ja-JP')}`
}

export default function WebsitePage() {
  const [lang, setLang] = useState(() => {
    try {
      return window.localStorage.getItem(LANG_KEY) === 'ja' ? 'ja' : 'id'
    } catch {
      return 'id'
    }
  })
  const t = text[lang]

  useEffect(() => {
    try {
      window.localStorage.setItem(LANG_KEY, lang)
    } catch {
      // localStorage tidak tersedia: bahasa tetap berlaku di halaman ini.
    }
    document.documentElement.lang = lang
    document.title = lang === 'ja' ? 'Salira — インドネシア料理店' : 'Salira — Restoran Indonesia'
  }, [lang])

  return (
    <div className="website-page">
      <header className="website-header">
        <a className="website-wordmark" href="/" aria-label="Salira">
          <span className="website-wordmark-name">Salira</span>
          <span className="website-wordmark-tag">{t.tagline}</span>
        </a>
        <nav className="website-nav" aria-label="Salira">
          <a href="#cerita">{t.navStory}</a>
          <a href="#menu">{t.navMenu}</a>
          <a href="#cara-pesan">{t.navOrder}</a>
          <a href="#kunjungi">{t.navVisit}</a>
        </nav>
        <div className="website-lang" role="group" aria-label="Bahasa / 言語">
          <button
            type="button"
            className={lang === 'id' ? 'is-active' : ''}
            onClick={() => setLang('id')}
            aria-pressed={lang === 'id'}
          >
            ID
          </button>
          <button
            type="button"
            className={lang === 'ja' ? 'is-active' : ''}
            onClick={() => setLang('ja')}
            aria-pressed={lang === 'ja'}
          >
            日本語
          </button>
        </div>
      </header>

      <main>
        <section className="website-hero">
          <div className="website-hero-inner">
            <div className="website-hero-copy">
              <p className="website-kicker website-kicker--light">{t.heroKicker}</p>
              <h1>{t.heroTitle}</h1>
              <p className="website-hero-body">{t.heroBody}</p>
              <div className="website-hero-actions">
                <a className="website-btn website-btn--gold" href="#cara-pesan">
                  {t.heroOrder}
                </a>
                <a className="website-btn website-btn--ghost" href="#menu">
                  {t.heroMenu}
                </a>
              </div>
              <p className="website-sample-note">{t.sampleNote}</p>
            </div>
            <figure className="website-hero-visual">
              <img
                className="website-hero-photo"
                src={websiteSample.heroImage}
                alt={websiteSample.heroAlt[lang]}
                width="1600"
                height="1066"
                fetchPriority="high"
              />
            </figure>
          </div>
        </section>

        <section className="website-section" id="cerita">
          <div className="website-section-inner website-story">
            <div>
              <p className="website-kicker">{t.storyKicker}</p>
              <h2>{t.storyTitle}</h2>
            </div>
            <div className="website-story-body">
              <p>{t.storyBody1}</p>
              <p>{t.storyBody2}</p>
            </div>
          </div>
        </section>

        <section className="website-section website-section--tinted" id="menu">
          <div className="website-section-inner">
            <p className="website-kicker">{t.menuKicker}</p>
            <h2>{t.menuTitle}</h2>
            <div className="website-menu-grid">
              {websiteSample.signatureMenu.map((dish) => (
                <article className="website-dish" key={dish.id}>
                  <img
                    className="website-dish-photo"
                    src={dish.image}
                    alt={dish.imageAlt[lang]}
                    width="900"
                    height="600"
                    loading="lazy"
                  />
                  <div className="website-dish-body">
                    <div className="website-dish-head">
                      <h3>{dish.name[lang]}</h3>
                      <span className="website-dish-price">{formatYen(dish.priceYen)}</span>
                    </div>
                    <p>{dish.desc[lang]}</p>
                  </div>
                </article>
              ))}
            </div>
            <p className="website-menu-note">{t.menuNote}</p>
          </div>
        </section>

        <section className="website-section" id="cara-pesan">
          <div className="website-section-inner">
            <p className="website-kicker">{t.orderKicker}</p>
            <h2>{t.orderTitle}</h2>
            <ol className="website-steps">
              {t.steps.map((step, index) => (
                <li className="website-step" key={step.title}>
                  <span className="website-step-number">{index + 1}</span>
                  <h3>{step.title}</h3>
                  <p>{step.body}</p>
                </li>
              ))}
            </ol>
            <a className="website-btn website-btn--primary" href="#kunjungi">
              {t.orderCta}
            </a>
          </div>
        </section>

        <section className="website-section website-section--dark" id="kunjungi">
          <div className="website-section-inner">
            <p className="website-kicker website-kicker--light">{t.visitKicker}</p>
            <h2>{t.visitTitle}</h2>
            <div className="website-visit-grid">
              <div>
                <h3>{t.hoursLabel}</h3>
                {websiteSample.visit.hours.map((row) => (
                  <p className="website-visit-row" key={row.days.id}>
                    <span>{row.days[lang]}</span>
                    <strong>{row.time[lang]}</strong>
                  </p>
                ))}
              </div>
              <div>
                <h3>{t.addressLabel}</h3>
                <p>{websiteSample.visit.address[lang]}</p>
              </div>
              <div>
                <h3>{t.phoneLabel} / WhatsApp</h3>
                <p><a href="https://wa.me/818022104889" target="_blank" rel="noreferrer">{websiteSample.visit.phone}</a></p>
              </div>
            </div>
            <a className="website-map" href="https://www.google.com/maps/search/?api=1&query=Cafe+SALIRA+4235-5+Daimachi+Moka+Tochigi+321-4306" target="_blank" rel="noreferrer" aria-label="Buka Cafe SALIRA di Google Maps">
              <iframe title="Peta Cafe SALIRA" loading="lazy"
                src="https://www.google.com/maps?q=4235-5%20Daimachi%2C%20Moka%2C%20Tochigi%20321-4306&output=embed" />
              <span>Buka di Google Maps / Googleマップで開く</span>
            </a>
          </div>
        </section>
      </main>

      <footer className="website-footer">
        <div className="website-footer-inner">
          <div>
            <span className="website-footer-name">Salira</span>
            <span className="website-footer-tag">{t.footerTagline}</span>
          </div>
          <div className="website-footer-meta">
            <span>© {new Date().getFullYear()} {t.rights}</span>
            <a href="/cashier">{t.staffLogin}</a>
          </div>
        </div>
      </footer>
      <a className="website-wa-float" href="https://wa.me/818022104889" target="_blank" rel="noreferrer"
        aria-label="Chat WhatsApp Salira 080-2210-4889" title="WhatsApp Salira">
        <svg viewBox="0 0 32 32" width="30" height="30" fill="#fff" aria-hidden="true"><path d="M16 3C9.4 3 4 8.3 4 14.9c0 2.6.8 5 2.3 7L4.6 29l7.3-1.9a11.9 11.9 0 0 0 4.1.7c6.6 0 12-5.3 12-11.9S22.6 3 16 3zm0 21.7a9.7 9.7 0 0 1-4.9-1.3l-.4-.2-3.6 1 1-3.5-.2-.4a9.7 9.7 0 1 1 8.1 4.4zm5.3-7.2c-.3-.1-1.7-.8-2-.9-.3-.1-.5-.1-.7.1l-.9 1.1c-.2.2-.3.2-.6.1a8 8 0 0 1-3.9-3.4c-.3-.5.3-.5.8-1.6.1-.2 0-.4 0-.5l-.9-2.2c-.2-.6-.5-.5-.7-.5h-.6c-.2 0-.5.1-.8.4-.3.3-1 1-1 2.5s1.1 2.9 1.2 3.1c.1.2 2.1 3.3 5.2 4.6.7.3 1.3.5 1.7.6.7.2 1.4.2 1.9.1.6-.1 1.7-.7 2-1.4.2-.7.2-1.3.1-1.4 0-.2-.2-.2-.5-.4z"/></svg>
      </a>
    </div>
  )
}
