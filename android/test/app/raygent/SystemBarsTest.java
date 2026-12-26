package app.raygent;

public class SystemBarsTest {
    public static void main(String[] args) {
        int checks = 0;
        for (int nav : new int[] {24, 144}) { // gesture and three-button fixtures in pixels
            for (int color : new int[] {0xffffffff, 0xfffff7e0, 0xff000000, 0xff202124}) {
                if (SystemBars.darkIcons(color) != (color == 0xffffffff || color == 0xfffff7e0))
                    throw new AssertionError("bar contrast");
                if (SystemBars.bottom(nav, 0) != nav || SystemBars.bottom(nav, 720) != 720
                        || SystemBars.bottom(nav, 12) != nav)
                    throw new AssertionError("keyboard overlap");
                checks++;
            }
        }
        System.out.println(checks + " bar contrast, navigation and keyboard combinations passed");
    }
}
