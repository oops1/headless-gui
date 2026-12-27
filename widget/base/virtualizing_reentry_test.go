package base

import (
	"fmt"
	"image"
	"testing"
)

func vicItems(n int) []interface{} {
	out := make([]interface{}, n)
	for i := range out {
		out[i] = i
	}
	return out
}

// Фабрика строки очищает данные, пока идёт постройка окна: устаревший проход
// не вправе вернуть свои строки ни в кэш, ни в дети.
func TestVirtualizing_BuilderClearsItems(t *testing.T) {
	v := NewVirtualizingItemsControl()
	v.Buffer = 0
	v.SetBounds(image.Rect(0, 0, 200, 140))
	cleared := false
	v.SetItemBuilder(func(item interface{}, index int) Widget {
		if index == 2 && !cleared {
			cleared = true
			v.SetItems(nil)
		}
		return NewLabel("row", win10.LabelText)
	})
	v.SetItems(vicItems(50))
	if !cleared {
		t.Fatal("фабрика не вызывалась")
	}
	if n := len(v.Children()); n != 0 {
		t.Fatalf("после очистки осталось детей: %d", n)
	}
	v.mu.Lock()
	n := len(v.cache)
	v.mu.Unlock()
	if n != 0 {
		t.Fatalf("после очистки в кэше строк: %d", n)
	}
}

// Фабрика строки прокручивает список: строки из кэша общие у вложенного и
// внешнего проходов, и внешний (устаревший) не должен расставить их по старой
// прокрутке.
func TestVirtualizing_BuilderScrolls(t *testing.T) {
	v := NewVirtualizingItemsControl()
	v.Buffer = 0
	v.ItemHeight = 28
	v.SetBounds(image.Rect(0, 0, 200, 140))
	nested := false
	armed := false
	v.SetItemBuilder(func(item interface{}, index int) Widget {
		if armed && !nested {
			nested = true
			v.ScrollBy(-28)
		}
		return NewLabel("row", win10.LabelText)
	})
	v.SetItems(vicItems(50))
	v.ScrollBy(56)
	armed = true
	v.ScrollBy(-28) // строит строку сверху, а её фабрика прокручивает ещё раз
	if !nested {
		t.Fatal("вложенная прокрутка не случилась")
	}
	if v.ScrollY() != 0 {
		t.Fatalf("scrollY = %d, ждали 0", v.ScrollY())
	}
	kids := v.Children()
	if len(kids) == 0 {
		t.Fatal("детей нет")
	}
	for i, c := range kids {
		if got, want := c.Bounds().Min.Y, i*28; got != want {
			t.Fatalf("строка %d стоит на y=%d, ждали %d", i, got, want)
		}
	}
}

// Другая горутина сменила данные, пока проход строил строки по прежним: его
// строки не должны попасть в очищенный кэш — иначе новый проход принял бы их
// за готовые и показал старые данные на новых индексах.
func TestVirtualizing_SetItemsDuringBuild(t *testing.T) {
	v := NewVirtualizingItemsControl()
	v.Buffer = 0
	v.SetBounds(image.Rect(0, 0, 200, 140))
	oldItems := make([]interface{}, 50)
	newItems := make([]interface{}, 50)
	for i := range oldItems {
		oldItems[i] = fmt.Sprintf("old-%d", i)
		newItems[i] = fmt.Sprintf("new-%d", i)
	}
	hit := false
	v.SetItemBuilder(func(item interface{}, index int) Widget {
		if !hit && index == 5 {
			hit = true
			// «Другая горутина» выполнила первую половину SetItems(newItems):
			v.mu.Lock()
			v.items = newItems
			v.cache = map[int]Widget{}
			v.clampScrollLocked()
			v.mu.Unlock()
		}
		return NewLabel(item.(string), win10.LabelText)
	})
	v.SetItems(oldItems) // проход A
	if !hit {
		t.Fatal("хук не сработал")
	}
	v.updateVisible() // вторая половина SetItems другой горутины (проход B)
	if got := v.Children()[0].(*Label).Text(); got != "new-0" {
		t.Fatalf("после SetItems(new) показана строка %q", got)
	}
}

// Колесо у края ничего не сдвигает и не должно обрывать идущую постройку
// строк: за ним не идёт новый проход, и список остался бы пустым.
func TestVirtualizing_WheelAtEdgeDuringBuild(t *testing.T) {
	v := NewVirtualizingItemsControl()
	v.Buffer = 0
	v.SetBounds(image.Rect(0, 0, 200, 140))
	hit := false
	v.SetItemBuilder(func(item interface{}, index int) Widget {
		if !hit {
			hit = true
			if v.OnMouseButton(MouseEvent{X: 10, Y: 10, Button: MouseWheelUp, Pressed: true}) {
				t.Error("колесо у верхнего края сообщило о сдвиге")
			}
		}
		return NewLabel("row", win10.LabelText)
	})
	v.SetItems(vicItems(50))
	if !hit {
		t.Fatal("фабрика не вызывалась")
	}
	if n := len(v.Children()); n == 0 {
		t.Fatal("после колеса у края строк нет")
	}
}
