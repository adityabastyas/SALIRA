package db

import "testing"

func TestCalcTaxTotalDuaMode(t *testing.T) {
	cases := []struct {
		subtotal, percent  int
		enabled, excluded  bool
		wantTax, wantTotal int
	}{
		{3200, 10, true, true, 320, 3520},  // belum termasuk: ditambah, round
		{999, 10, true, true, 100, 1099},   // ditambah tetap round (perilaku lama)
		{3200, 10, true, false, 290, 3200}, // sudah termasuk: floor 切り捨て
		{1000, 8, true, true, 80, 1080},
		{1000, 8, true, false, 74, 1000}, // floor(8000/108)
		{1080, 8, true, false, 80, 1080},
		{3200, 10, false, true, 0, 3200},
		{3200, 10, false, false, 0, 3200},
		{0, 10, true, false, 0, 0},
		{999, 10, true, false, 90, 999}, // floor(9990/110)
	}
	for _, c := range cases {
		tax, total := CalcTaxTotal(c.subtotal, c.percent, c.enabled, c.excluded)
		if tax != c.wantTax || total != c.wantTotal {
			t.Errorf("CalcTaxTotal(%d,%d,%v,%v)=(%d,%d) mau (%d,%d)",
				c.subtotal, c.percent, c.enabled, c.excluded, tax, total, c.wantTax, c.wantTotal)
		}
	}
}

func TestCalcTaxGroupsCampuran(t *testing.T) {
	// Campuran standar 3200@10% + ringan 1000@8%.
	in := []TaxGroup{
		{RateType: "standard", Percent: 10, Subtotal: 3200},
		{RateType: "reduced", Percent: 8, Subtotal: 600},
		{RateType: "reduced", Percent: 8, Subtotal: 400},
	}
	groups, tax, total := CalcTaxGroups(in, true, true)
	if len(groups) != 2 || groups[0].TaxAmount != 320 || groups[1].Subtotal != 1000 || groups[1].TaxAmount != 80 || tax != 400 || total != 4600 {
		t.Errorf("ditambah: groups=%+v tax=%d total=%d", groups, tax, total)
	}
	groups, tax, total = CalcTaxGroups(in, true, false)
	// floor per kelompok: 3200->290, 1000@8%->74.
	if len(groups) != 2 || groups[0].TaxAmount != 290 || groups[1].TaxAmount != 74 || tax != 364 || total != 4200 {
		t.Errorf("termasuk: groups=%+v tax=%d total=%d", groups, tax, total)
	}
	_, tax, total = CalcTaxGroups(in, false, true)
	if tax != 0 || total != 4200 {
		t.Errorf("nonaktif: tax=%d total=%d", tax, total)
	}
}

func TestTabehodaiTanpaPajakExtrasKena(t *testing.T) {
	// Keputusan lama: tabehodai sendiri tanpa pajak dua mode.
	// Contoh 2 orang x 2000 = 4000 + extras ringan 1000@8%.
	// Yang masuk CalcTaxGroups hanya extras; total = 4000 + hasil extras.
	extras := []TaxGroup{{RateType: "reduced", Percent: 8, Subtotal: 1000}}
	_, tax, extrasTotal := CalcTaxGroups(extras, true, true) // ditambah
	if tax != 80 || 4000+extrasTotal != 5080 {
		t.Errorf("ditambah: tax=%d total=%d mau 80/5080", tax, 4000+extrasTotal)
	}
	_, tax, extrasTotal = CalcTaxGroups(extras, true, false) // termasuk
	if tax != 74 || 4000+extrasTotal != 5000 {
		t.Errorf("termasuk: tax=%d total=%d mau 74/5000", tax, 4000+extrasTotal)
	}
	// Tanpa extras: tidak ada pajak sama sekali.
	_, tax, extrasTotal = CalcTaxGroups(nil, true, true)
	if tax != 0 || 4000+extrasTotal != 4000 {
		t.Errorf("tanpa extras: tax=%d total=%d mau 0/4000", tax, 4000+extrasTotal)
	}
}
