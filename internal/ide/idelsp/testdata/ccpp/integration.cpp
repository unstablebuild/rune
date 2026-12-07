// Uses the shapes only when RUNE_INTEGRATION is defined, which no
// compile command does.
#include "shapes.hpp"

#ifdef RUNE_INTEGRATION
double unit_area() {
  shapes::Square unit(1);
  const shapes::Shape &shape = unit;
  return shape.area();
}
#endif
