// ============================================================
// DATA WEBSITE SALIRA — CAMPURAN DATA ASLI DAN CONTOH
// ------------------------------------------------------------
// Jam buka, alamat, dan nomor telepon di bawah ini DATA ASLI
// (jam buka dari Aditya 2026-12-23: 11:00-21:00, Senin dan Selasa
// libur; alamat/telepon dari Aditya 2026-12-20). Foto/ilustrasi,
// menu, dan harga masih CONTOH, menunggu data asli dari pemilik
// restoran (menu + harga yen, logo).
//
// Cara mengganti nanti: ubah isi file ini saja. Komponen
// WebsitePage.jsx membaca semuanya dari sini, jadi tidak perlu
// menyentuh kode tampilan.
// ============================================================

export const websiteSample = {
  // CONTOH: foto hero hasil generate AI (bukan foto asli Salira),
  // file lokal di frontend/public/images/website/. Ganti dengan foto
  // asli restoran sebelum website dipakai publik. Lihat PHOTOS.md
  // di folder foto itu.
  heroImage: '/images/website/hero.jpg',
  heroAlt: {
    id: 'Foto contoh nasi campur dengan rendang, ayam bumbu, telur, dan sambal',
    ja: 'レンダン、鶏のスパイス煮、卵、サンバルを盛ったナシチャンプルのサンプル写真',
  },
  // CONTOH: menu andalan + harga yen contoh.
  signatureMenu: [
    {
      id: 'nasi-campur',
      priceYen: 1280,
      image: '/images/website/menu-1.jpg', // CONTOH, foto generate AI
      imageAlt: { id: 'Foto contoh nasi campur Salira', ja: 'サリラ・ナシチャンプルのサンプル写真' },
      name: { id: 'Nasi Campur Salira', ja: 'サリラ・ナシチャンプル' },
      desc: {
        id: 'Nasi hangat, rendang sapi, ayam bumbu, telur, sambal, dan lalapan dalam satu piring.',
        ja: '温かいご飯にビーフレンダン、鶏のスパイス煮、卵、サンバル、野菜を盛り合わせた一皿。',
      },
    },
    {
      id: 'rendang',
      priceYen: 1480,
      image: '/images/website/menu-2.jpg', // CONTOH, foto generate AI
      imageAlt: { id: 'Foto contoh rendang sapi', ja: 'ビーフレンダンのサンプル写真' },
      name: { id: 'Rendang Sapi', ja: 'ビーフレンダン' },
      desc: {
        id: 'Daging sapi dimasak perlahan dengan santan dan rempah sampai bumbunya meresap.',
        ja: '牛肉をココナッツミルクと香辛料でじっくり煮込んだ、インドネシアの代表料理。',
      },
    },
    {
      id: 'sate',
      priceYen: 980,
      image: '/images/website/menu-3.jpg', // CONTOH, foto generate AI
      imageAlt: { id: 'Foto contoh sate ayam saus kacang', ja: 'ピーナッツソースのサテ・アヤムのサンプル写真' },
      name: { id: 'Sate Ayam', ja: 'サテ・アヤム' },
      desc: {
        id: 'Sate ayam bakar dengan saus kacang gurih dan bawang goreng.',
        ja: '炭火で焼いた鶏串に、濃厚なピーナッツソースと揚げ玉ねぎを添えて。',
      },
    },
    {
      id: 'es-cendol',
      priceYen: 580,
      image: '/images/website/menu-4.jpg', // CONTOH, foto generate AI
      imageAlt: { id: 'Foto contoh es cendol', ja: 'エス・チェンドルのサンプル写真' },
      name: { id: 'Es Cendol', ja: 'エス・チェンドル' },
      desc: {
        id: 'Minuman santan dan gula aren dengan cendol pandan, segar untuk penutup.',
        ja: 'ココナッツミルクとパームシュガー、パンダンのチェンドル入りデザートドリンク。',
      },
    },
  ],

  // DATA ASLI: jam buka dari Aditya 2026-12-23 (11:00-21:00,
  // Senin dan Selasa libur), alamat/telepon dari Aditya 2026-12-20.
  visit: {
    hours: [
      {
        days: { id: 'Rabu – Minggu', ja: '水曜 – 日曜' },
        time: { id: '11:00 – 21:00', ja: '11:00 – 21:00' },
      },
      {
        days: { id: 'Senin – Selasa', ja: '月曜・火曜' },
        time: { id: 'Libur', ja: '定休日' },
      },
    ],
    address: {
      id: 'Cafe SALIRA (Indonesia Restaurant & Halal Food), 4235-5 Daimachi, Moka, Tochigi 321-4306 — makanan Indonesia halal, ada musala',
      ja: 'Cafe SALIRA（インドネシア料理・ハラルフード）〒321-4306 栃木県真岡市台町4235-5 — ハラル対応、礼拝スペースあり',
    },
    phone: '080-2210-4889', // WhatsApp Salira (dari Aditya 2026-12-20)
  },
}
