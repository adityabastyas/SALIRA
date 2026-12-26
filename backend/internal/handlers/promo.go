package handlers

// Promo paket produk toko (migrasi 011).
//
// Aturan: hanya produk yang SAMA, tidak campur antarproduk.
// Satuan ¥350, paket 3 = ¥1.000:
//   qty 2 = ¥700, 3 = ¥1.000, 4 = ¥1.350, 6 = ¥2.000, 7 = ¥2.350.
// Rumus integer yen, tanpa pembulatan per item:
//   bundles  = qty / promo_qty
//   discount = bundles * (promo_qty*harga_satuan - promo_price)
//   efektif  = qty*harga_satuan - discount
// Admin mengatur generik per produk: promo_enabled, promo_qty,
// promo_price. Setiap penjualan menyimpan snapshot konfigurasinya,
// jadi mengubah promo di Admin tidak mengubah struk/History lama.
// Pajak dihitung dari subtotal EFEKTIF sesudah promo mengikuti
// mode sistem: mode termasuk total promo tetap yang dibayar
// (pajak porsi di dalam), mode ditambah pajak di atas efektif.

type PromoLine struct {
	ProductID  int64  `json:"product_id"`
	Name       string `json:"name"`
	Qty        int    `json:"qty"`
	UnitPrice  int    `json:"unit_price"`
	PromoQty   int    `json:"promo_qty"`
	PromoPrice int    `json:"promo_price"`
	Bundles    int    `json:"bundles"`
	Gross      int    `json:"gross_subtotal"`
	Discount   int    `json:"promo_discount"`
	Effective  int    `json:"subtotal"`
}

func calcPromo(qty, unitPrice int, enabled bool, promoQty, promoPrice int) (bundles, discount, gross, effective int) {
	gross = qty * unitPrice
	effective = gross
	if !enabled || promoQty < 2 || qty < promoQty {
		return 0, 0, gross, effective
	}
	perBundle := promoQty*unitPrice - promoPrice
	if perBundle <= 0 {
		return 0, 0, gross, effective
	}
	bundles = qty / promoQty
	discount = bundles * perBundle
	effective = gross - discount
	return bundles, discount, gross, effective
}

func promoLine(productID int64, name string, qty, unitPrice int, enabled bool, promoQty, promoPrice int) PromoLine {
	bundles, discount, gross, effective := calcPromo(qty, unitPrice, enabled, promoQty, promoPrice)
	return PromoLine{
		ProductID: productID, Name: name, Qty: qty, UnitPrice: unitPrice,
		PromoQty: promoQty, PromoPrice: promoPrice, Bundles: bundles,
		Gross: gross, Discount: discount, Effective: effective,
	}
}

// validPromoConfig memvalidasi konfigurasi promo satu produk.
// Promo aktif wajib paket minimal 2 dan harga paket lebih murah
// daripada membeli satuan, supaya kasir tidak pernah membayar
// lebih mahal karena promo yang salah atur.
func validPromoConfig(price int, enabled bool, promoQty, promoPrice int) string {
	if promoQty < 0 || promoQty > 999 {
		return "jumlah paket promo harus 0-999"
	}
	if promoPrice < 0 {
		return "harga paket promo tidak boleh negatif"
	}
	if !enabled {
		return ""
	}
	if promoQty < 2 {
		return "promo aktif wajib jumlah paket minimal 2"
	}
	if promoPrice >= promoQty*price {
		return "harga paket promo harus lebih murah daripada harga satuan dikali jumlah paket"
	}
	return ""
}

// promoLinesFromBillShopItems menyusun ulang baris promo dari
// snapshot barang toko yang sudah lunas (replay/cetak ulang),
// dengan agregasi produk yang sama seperti computeBill.
func promoLinesFromBillShopItems(items []BillShopItem) []PromoLine {
	type key struct {
		productID  int64
		price      int
		enabled    bool
		promoQty   int
		promoPrice int
	}
	qtyByKey := map[key]int{}
	nameByKey := map[key]string{}
	order := []key{}
	for _, it := range items {
		k := key{it.ProductID, it.Price, it.PromoEnabled, it.PromoQty, it.PromoPrice}
		if _, ok := qtyByKey[k]; !ok {
			order = append(order, k)
			nameByKey[k] = it.Name
		}
		qtyByKey[k] += it.Qty
	}
	out := []PromoLine{}
	for _, k := range order {
		line := promoLine(k.productID, nameByKey[k], qtyByKey[k], k.price, k.enabled, k.promoQty, k.promoPrice)
		if line.Discount > 0 {
			out = append(out, line)
		}
	}
	return out
}
